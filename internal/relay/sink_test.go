package relay

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type flakyWriteLog struct {
	path       string
	failOnSave int
	calls      int
}

func (l *flakyWriteLog) Load() (WriteLogState, error) {
	return (FileWriteLog{Path: l.path}).Load() //nolint:wrapcheck // test adapter preserves the file contract
}

func (l *flakyWriteLog) Save(state WriteLogState) error {
	l.calls++
	if l.calls == l.failOnSave {
		return errors.New("write log save blocked")
	}
	return (FileWriteLog{Path: l.path}).Save(state) //nolint:wrapcheck // test adapter preserves the file contract
}

type fakeTransport struct { //nolint:govet // fieldalignment: test-only fields are grouped by use
	sendErr     error
	messagesErr error
	rows        []HistoryRow
	sends       []HistoryRow
	beforeIDs   []string
	onSend      func()
	mu          sync.Mutex
}

func (f *fakeTransport) Send(_ context.Context, team, from, to, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, HistoryRow{Team: team, From: from, To: to, Body: body})
	if f.onSend != nil {
		f.onSend()
	}
	return f.sendErr
}

func (f *fakeTransport) Messages(_ context.Context, team, beforeID string, limit int) ([]HistoryRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.messagesErr != nil {
		return nil, f.messagesErr
	}
	f.beforeIDs = append(f.beforeIDs, beforeID)
	rows := append([]HistoryRow(nil), f.rows...)
	end := len(rows)
	if beforeID != "" {
		anchor := -1
		for i, row := range rows {
			if row.ID == beforeID {
				anchor = i
			}
		}
		if anchor < 0 {
			return nil, fmt.Errorf("missing fake before id %q", beforeID)
		}
		end = anchor
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	return append([]HistoryRow(nil), rows[start:end]...), nil
}

func (f *fakeTransport) sendCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sends)
}

func validWrite() Write {
	return Write{
		Source: Source{Host: "ssh:build", Team: "panemux", RowID: "row-1"},
		Team:   "panemux", From: "worker@ssh:build", To: "orch", Body: "payload",
	}
}

func newTestSink(t *testing.T, path string, transport *fakeTransport) *Sink {
	t.Helper()
	sink, err := NewFileSink(path, transport)
	require.NoError(t, err)
	return sink
}

func TestValidateWriteRejectsBeforeTransport(t *testing.T) {
	for _, test := range []struct { //nolint:govet // fieldalignment: test-only table grouped by use
		name   string
		mutate func(*Write)
	}{
		{name: "source host empty", mutate: func(w *Write) { w.Source.Host = "" }},
		{name: "source host control", mutate: func(w *Write) { w.Source.Host = "bad\nhost" }},
		{name: "row id empty", mutate: func(w *Write) { w.Source.RowID = "" }},
		{name: "row id control", mutate: func(w *Write) { w.Source.RowID = "row\x00" }},
		{name: "source team empty", mutate: func(w *Write) { w.Source.Team = "" }},
		{name: "id team mismatch", mutate: func(w *Write) { w.Source.Team = "other" }},
		{name: "team invalid", mutate: func(w *Write) { w.Team = "bad/team"; w.Source.Team = "bad/team" }},
		{name: "from invalid", mutate: func(w *Write) { w.From = "bad from" }},
		{name: "qualified system sender", mutate: func(w *Write) { w.From = "_system@local" }},
		{name: "to invalid", mutate: func(w *Write) { w.To = "bad/to" }},
		{name: "body NUL", mutate: func(w *Write) { w.Body = "bad\x00body" }},
		{name: "body empty", mutate: func(w *Write) { w.Body = "" }},
		{name: "body only trailing newlines", mutate: func(w *Write) { w.Body = "\n\n" }},
		{name: "body over relay limit", mutate: func(w *Write) { w.Body = strings.Repeat("x", MaxBodyBytes+1) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			transport := &fakeTransport{}
			sink := newTestSink(t, filepath.Join(t.TempDir(), "relay-writes.json"), transport)
			write := validWrite()
			test.mutate(&write)
			err := sink.Write(context.Background(), write)
			require.ErrorIs(t, err, ErrInvalidWrite)
			assert.Zero(t, transport.sendCount(), "invalid input must be rejected before send.sh can run")
		})
	}
}

func TestCanonicalBody(t *testing.T) {
	for _, test := range []struct {
		name  string
		input string
		want  string
	}{
		{name: "unchanged", input: "payload", want: "payload"},
		{name: "multiple trailing LF", input: "payload\n\n", want: "payload"},
		{name: "CR before trailing LF", input: "payload\r\n", want: "payload\r"},
		{name: "leading LF", input: "\npayload\n", want: "\npayload"},
		{name: "embedded LF", input: "first\nsecond\n", want: "first\nsecond"},
		{name: "trailing spaces preserved", input: "payload  \n", want: "payload  "},
		{name: "LF only becomes empty", input: "\n\n", want: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, CanonicalBody(test.input))
		})
	}
}

func TestSinkSuppressesDuplicateAcrossRestartAndKeepsBoundedRecentRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	transport := &fakeTransport{}
	write := validWrite()
	sink := newTestSink(t, path, transport)

	require.NoError(t, sink.Write(context.Background(), write))
	require.NoError(t, sink.Write(context.Background(), write))
	assert.Equal(t, 1, transport.sendCount(), "a repeated source row ID is an acknowledged duplicate")

	restarted := newTestSink(t, path, transport)
	require.NoError(t, restarted.Write(context.Background(), write))
	assert.Equal(t, 1, transport.sendCount(), "the written record must survive an agent restart")

	next := write
	next.Source.RowID = "row-2"
	next.Body = "next"
	require.NoError(t, restarted.Write(context.Background(), next))
	assert.Equal(t, 2, transport.sendCount())

	log, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(log), "row-2")
	assert.Contains(t, string(log), "row-1", "recent written rows must remain available for batch replay dedupe")
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
}

func TestSinkTreatsChangedCompletedContentAsANewWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	transport := &fakeTransport{}
	write := validWrite()
	sink := newTestSink(t, path, transport)
	require.NoError(t, sink.Write(context.Background(), write))

	changed := write
	changed.Body = "different"
	require.NoError(t, sink.Write(context.Background(), changed))
	assert.Equal(t, 2, transport.sendCount(),
		"only the identical completed tuple is a duplicate; endpoint replacement stays outside sink identity")
}

func writeForRow(write Write, id, body string) Write {
	result := write
	result.Source.RowID = id
	result.Body = body
	return result
}

func TestSinkSuppressesReplayedBatchAfterCrashBeforeCursorPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	transport := &fakeTransport{}
	write := validWrite()
	sink := newTestSink(t, path, transport)
	batch := []Write{
		writeForRow(write, "row-1", "first"),
		writeForRow(write, "row-2", "second"),
		writeForRow(write, "row-3", "third"),
	}
	for _, row := range batch {
		require.NoError(t, sink.Write(context.Background(), row))
	}
	require.Equal(t, 3, transport.sendCount())

	// A crash or reconnect can replay a batch whose completion the publisher
	// could not record. Every completed row must still be recognized.
	restarted := newTestSink(t, path, transport)
	for _, row := range batch {
		require.NoError(t, restarted.Write(context.Background(), row))
	}
	assert.Equal(t, 3, transport.sendCount(), "replaying a completed batch must not duplicate any row")
}

func TestSinkTreatsChangedOlderRetainedContentAsANewWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	transport := &fakeTransport{}
	write := validWrite()
	sink := newTestSink(t, path, transport)
	first := writeForRow(write, "row-1", "first")
	require.NoError(t, sink.Write(context.Background(), first))
	require.NoError(t, sink.Write(context.Background(), writeForRow(write, "row-2", "second")))

	changed := writeForRow(write, "row-1", "different")
	require.NoError(t, sink.Write(context.Background(), changed))
	assert.Equal(t, 3, transport.sendCount(),
		"a retained older row deduplicates only the identical tuple, not a same-ID collision")
}

func TestSinkWrittenRecordsHaveACountBound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	transport := &fakeTransport{}
	write := validWrite()
	sink := newTestSink(t, path, transport)
	for i := 0; i <= writtenRecordLimit; i++ {
		row := writeForRow(write, fmt.Sprintf("row-%d", i), fmt.Sprintf("payload-%d", i))
		require.NoError(t, sink.Write(context.Background(), row))
	}

	sink.mu.Lock()
	retained := len(sink.state.Sources[write.Source.Host][write.Source.Team].Written)
	sink.mu.Unlock()
	assert.Equal(t, writtenRecordLimit, retained, "the dedupe record must be count-bounded")

	oldest := writeForRow(write, "row-0", "payload-0")
	before := transport.sendCount()
	require.NoError(t, sink.Write(context.Background(), oldest))
	assert.Equal(t, before+1, transport.sendCount(),
		"the row evicted by the bound is outside the duplicate-suppression window")
}

func TestSinkCompletedRecordStoresDigestAndLengthInsteadOfBody(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	transport := &fakeTransport{}
	write := validWrite()
	write.Body = strings.Repeat("0123456789abcdef", 1024)
	sink := newTestSink(t, path, transport)

	require.NoError(t, sink.Write(context.Background(), write))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	persisted := string(data)
	sum := sha256.Sum256([]byte(write.Body))
	assert.NotContains(t, persisted, write.Body, "completed rows must not become a second plaintext message store")
	assert.NotContains(t, persisted, `"body":`, "only an unresolved intent may retain the body")
	assert.Contains(t, persisted, fmt.Sprintf(`"body_sha256":"%x"`, sum))
	assert.Contains(t, persisted, fmt.Sprintf(`"body_length":%d`, len(write.Body)))
	assert.Less(t, len(data), len(write.Body),
		"digest-only completed rows keep the durable file bounded independently of body size")

	restarted := newTestSink(t, path, transport)
	require.NoError(t, restarted.Write(context.Background(), write))
	assert.Equal(t, 1, transport.sendCount(), "digest and length must be enough for duplicate suppression")
}

func TestSinkAbandonsIntentWhenTransportProvesWriteNotStored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{sendErr: fmt.Errorf("send.sh refused before storing: %w", ErrWriteNotStored)}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))

	transport.sendErr = nil
	next := writeForRow(write, "row-2", "next")
	require.NoError(t, sink.Write(context.Background(), next))
	assert.Equal(t, 2, transport.sendCount(), "a certainly unstored intent must not block the next row")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(data), `"intent"`, "the certainly failed attempt is abandoned")
}

func TestSinkSettlesUncertainIntentBeforeAcceptingNextRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{sendErr: errors.New("response lost")}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))
	require.Equal(t, 1, transport.sendCount())

	transport.sendErr = nil
	next := writeForRow(write, "row-2", "next")
	require.NoError(t, sink.Write(context.Background(), next))
	assert.Equal(t, 3, transport.sendCount(), "the pending row is retried before the next row is written")
	transport.mu.Lock()
	bodies := []string{transport.sends[0].Body, transport.sends[1].Body, transport.sends[2].Body}
	transport.mu.Unlock()
	assert.Equal(t, []string{"payload", "payload", "next"}, bodies)
}

func TestSinkAcknowledgesCommittedUncertainIntentBeforeAcceptingNextRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{sendErr: errors.New("response lost after commit")}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))
	transport.rows = append(transport.rows, HistoryRow{
		ID: "written", Team: write.Team, From: write.From, To: write.To, Body: write.Body,
	})
	transport.sendErr = nil

	next := writeForRow(write, "row-2", "next")
	require.NoError(t, sink.Write(context.Background(), next))
	assert.Equal(t, 2, transport.sendCount(), "history proves the pending row, so only the next row is sent")
}

func TestSinkDoesNotAcceptNextRowWhileUncertaintyCannotBeSettled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{sendErr: errors.New("response lost")}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))

	transport.messagesErr = errors.New("history unavailable")
	next := writeForRow(write, "row-2", "next")
	err := sink.Write(context.Background(), next)
	require.ErrorContains(t, err, "resolve earlier relay write intent")
	assert.Equal(t, 1, transport.sendCount(), "the next row must wait until the earlier outcome is known")
}

func TestSinkCompletionSaveFailureIsReconciledBeforeNextRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{}
	log := &flakyWriteLog{path: path, failOnSave: 2}
	sink, err := NewSink(transport, log)
	require.NoError(t, err)
	require.ErrorContains(t, sink.Write(context.Background(), write), "record completed relay write")

	transport.rows = append(transport.rows, HistoryRow{
		ID: "written", Team: write.Team, From: write.From, To: write.To, Body: write.Body,
	})
	next := writeForRow(write, "row-2", "next")
	require.NoError(t, sink.Write(context.Background(), next))
	assert.Equal(t, 2, transport.sendCount(), "the completion-save failure is settled from history without resending")
}

func TestSinkRecordsIntentBeforeInvokingAgmsg(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{}
	transport.onSend = func() {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Contains(t, string(data), `"intent"`, "the intent must be durable before send.sh can commit")
		assert.Contains(t, string(data), write.Source.RowID)
	}
	sink := newTestSink(t, path, transport)
	require.NoError(t, sink.Write(context.Background(), write))
}

func TestSinkCanonicalBodyAcknowledgesUncertainWriteOnRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	write.Body = "payload\n\n"
	transport := &fakeTransport{sendErr: errors.New("response lost after remote write")}
	sink := newTestSink(t, path, transport)

	require.Error(t, sink.Write(context.Background(), write))
	require.Equal(t, 1, transport.sendCount())
	transport.mu.Lock()
	sends := append([]HistoryRow(nil), transport.sends...)
	transport.mu.Unlock()
	require.Len(t, sends, 1)
	assert.Equal(t, "payload", sends[0].Body, "send.sh must receive the canonical body")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"body":"payload"`, "the durable intent uses the stored body form")

	transport.rows = append(transport.rows, HistoryRow{
		ID: "written", Team: write.Team, From: write.From, To: write.To, Body: "payload",
	})
	transport.sendErr = nil
	restarted := newTestSink(t, path, transport)
	require.NoError(t, restarted.Write(context.Background(), write))
	assert.Equal(t, 1, transport.sendCount(), "the canonical stored row must acknowledge the retried write")
}

func TestSinkVerifiesUncertainIntentAgainstHistoryBeforeBaseline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{
		sendErr: errors.New("response lost"),
		rows:    []HistoryRow{{ID: "baseline", Team: write.Team, From: "someone", To: "orch", Body: "before"}},
	}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))
	require.Equal(t, 1, transport.sendCount())

	transport.rows = append(transport.rows,
		HistoryRow{ID: "written", Team: write.Team, From: write.From, To: write.To, Body: write.Body},
		HistoryRow{ID: "later", Team: write.Team, From: "someone", To: "orch", Body: "later"},
	)
	transport.sendErr = nil
	restarted := newTestSink(t, path, transport)
	require.NoError(t, restarted.Write(context.Background(), write))
	assert.Equal(t, 1, transport.sendCount(), "an exact tuple after the baseline proves the uncertain write")
}

func TestSinkResendsWhenExactTupleIsBeforeBaseline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{
		sendErr: errors.New("response lost"),
		rows: []HistoryRow{
			{ID: "older-copy", Team: write.Team, From: write.From, To: write.To, Body: write.Body},
			{ID: "baseline", Team: write.Team, From: "someone", To: "orch", Body: "before"},
		},
	}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))

	transport.sendErr = nil
	require.NoError(t, sink.Write(context.Background(), write))
	assert.Equal(t, 2, transport.sendCount(),
		"an exact tuple older than the baseline is not evidence of the uncertain send")
}

func TestSinkResendsWhenUncertainIntentIsAbsentBeforeBaseline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{
		sendErr: errors.New("send never committed"),
		rows:    []HistoryRow{{ID: "baseline", Team: write.Team, From: "someone", To: "orch", Body: "before"}},
	}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))
	require.Equal(t, 1, transport.sendCount())
	transport.sendErr = nil
	restarted := newTestSink(t, path, transport)
	require.NoError(t, restarted.Write(context.Background(), write))
	assert.Equal(t, 2, transport.sendCount(), "absence before the baseline means the first send did not commit")
}

func TestSinkRejectsConflictingRetryForSameUnresolvedRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{sendErr: errors.New("response lost")}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))

	conflicting := writeForRow(write, write.Source.RowID, "different")
	err := sink.Write(context.Background(), conflicting)
	require.ErrorIs(t, err, ErrInvalidWrite)
	assert.Equal(t, 1, transport.sendCount())
}

func TestSinkPropagatesBaselineReadFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	transport := &fakeTransport{messagesErr: errors.New("baseline unavailable")}
	sink := newTestSink(t, path, transport)
	err := sink.Write(context.Background(), validWrite())
	require.ErrorContains(t, err, "baseline")
	assert.Zero(t, transport.sendCount())
}

func TestSinkPropagatesIntentSaveFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	transport := &fakeTransport{}
	log := &flakyWriteLog{path: path, failOnSave: 1}
	sink, err := NewSink(transport, log)
	require.NoError(t, err)
	err = sink.Write(context.Background(), validWrite())
	require.ErrorContains(t, err, "record relay write intent")
	assert.Zero(t, transport.sendCount())
}

func TestSinkRetryReturnsErrorWhileResendRemainsUncertain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{sendErr: errors.New("response lost")}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))
	err := sink.Write(context.Background(), write)
	require.ErrorContains(t, err, "response lost")
	assert.Equal(t, 2, transport.sendCount())
}

func TestNewSinkPropagatesWriteLogLoadFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	require.NoError(t, os.WriteFile(path, []byte("not-json"), 0600))
	_, err := NewFileSink(path, &fakeTransport{})
	require.ErrorContains(t, err, "load write log")
}

func TestSinkVerificationFindsCommittedRowOnAnOlderPage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{
		sendErr: errors.New("response lost"),
		rows:    []HistoryRow{{ID: "baseline", Team: write.Team, From: "someone", To: "orch", Body: "before"}},
	}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))

	rows := []HistoryRow{
		{ID: "baseline", Team: write.Team, From: "someone", To: "orch", Body: "before"},
		{ID: "written", Team: write.Team, From: write.From, To: write.To, Body: write.Body},
	}
	for i := 0; i < writeHistoryPageSize; i++ {
		rows = append(rows, HistoryRow{
			ID: fmt.Sprintf("later-%03d", i), Team: write.Team, From: "someone", To: "orch", Body: "later",
		})
	}
	transport.rows = rows
	transport.sendErr = nil
	require.NoError(t, sink.Write(context.Background(), write))
	assert.Equal(t, 1, transport.sendCount(), "the committed row is found while paging back to the baseline")
}

func TestSinkResendsWhenBaselineIsAbsentFromDestinationHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{
		sendErr: errors.New("response lost"),
		rows:    []HistoryRow{{ID: "baseline", Team: write.Team, From: "someone", To: "orch", Body: "before"}},
	}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))

	transport.rows = []HistoryRow{{ID: "other", Team: write.Team, From: "someone", To: "orch", Body: "other"}}
	transport.sendErr = nil
	require.NoError(t, sink.Write(context.Background(), write))
	assert.Equal(t, 2, transport.sendCount(),
		"a missing baseline leaves the write unproven, so duplication is preferable to loss")

	next := writeForRow(write, "row-2", "next")
	require.NoError(t, sink.Write(context.Background(), next))
	assert.Equal(t, 3, transport.sendCount(), "settling the unproven write must unblock later rows")
}

func TestSinkResendsWhenExactTupleIsUnprovenWithoutBaseline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{
		sendErr: errors.New("response lost"),
		rows:    []HistoryRow{{ID: "baseline", Team: write.Team, From: "someone", To: "orch", Body: "before"}},
	}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))

	transport.rows = []HistoryRow{{
		ID: "unproven-copy", Team: write.Team, From: write.From, To: write.To, Body: write.Body,
	}}
	transport.sendErr = nil
	require.NoError(t, sink.Write(context.Background(), write))
	assert.Equal(t, 2, transport.sendCount(),
		"without the baseline the same tuple cannot be placed after the send attempt, so it is not proof")
}

func TestSinkVerificationReportsPaginationWithoutBackwardProgress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{sendErr: errors.New("response lost")}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))
	rows := make([]HistoryRow, 0, writeHistoryPageSize)
	for i := 0; i < writeHistoryPageSize; i++ {
		id := fmt.Sprintf("row-%03d", i)
		if i == 0 {
			id = ""
		}
		rows = append(rows, HistoryRow{ID: id, Team: write.Team, From: "someone", To: "orch", Body: "filler"})
	}
	transport.rows = rows
	err := sink.Write(context.Background(), write)
	require.ErrorContains(t, err, "no backward progress")
}

func TestSinkPropagatesHistoryReadFailureDuringRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{sendErr: errors.New("response lost")}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))

	transport.messagesErr = errors.New("history unavailable")
	restarted := newTestSink(t, path, transport)
	err := restarted.Write(context.Background(), write)
	require.ErrorContains(t, err, "history")
}

func TestSinkInitialNotStoredFailureReportsAbandonSaveFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	transport := &fakeTransport{sendErr: fmt.Errorf("send.sh refused before storing: %w", ErrWriteNotStored)}
	log := &flakyWriteLog{path: path, failOnSave: 2}
	sink, err := NewSink(transport, log)
	require.NoError(t, err)

	err = sink.Write(context.Background(), validWrite())
	require.ErrorIs(t, err, ErrWriteNotStored)
	require.ErrorContains(t, err, "abandoning the certainly unstored intent also failed")
	sink.mu.Lock()
	intent := sink.state.Sources[validWrite().Source.Host][validWrite().Source.Team].Intent
	sink.mu.Unlock()
	require.NotNil(t, intent, "a failed abandon must restore the durable in-memory intent")
}

func TestSinkRetryAbandonsIntentWhenTransportProvesWriteNotStored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{sendErr: errors.New("response lost")}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))

	transport.sendErr = fmt.Errorf("send.sh refused before storing: %w", ErrWriteNotStored)
	err := sink.Write(context.Background(), write)
	require.ErrorIs(t, err, ErrWriteNotStored)
	assert.Equal(t, 2, transport.sendCount())
	sink.mu.Lock()
	intent := sink.state.Sources[write.Source.Host][write.Source.Team].Intent
	sink.mu.Unlock()
	assert.Nil(t, intent, "a certainly unstored retry unblocks later rows once abandonment is durable")

	transport.sendErr = nil
	next := writeForRow(write, "row-2", "next")
	require.NoError(t, sink.Write(context.Background(), next))
	assert.Equal(t, 3, transport.sendCount())
}

func TestSinkRetryNotStoredFailureReportsAbandonSaveFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{sendErr: errors.New("response lost")}
	log := &flakyWriteLog{path: path}
	sink, err := NewSink(transport, log)
	require.NoError(t, err)
	require.Error(t, sink.Write(context.Background(), write))

	transport.sendErr = fmt.Errorf("send.sh refused before storing: %w", ErrWriteNotStored)
	log.failOnSave = 2
	err = sink.Write(context.Background(), write)
	require.ErrorIs(t, err, ErrWriteNotStored)
	require.ErrorContains(t, err, "abandoning the certainly unstored intent also failed")
	assert.Equal(t, 2, transport.sendCount())
	sink.mu.Lock()
	intent := sink.state.Sources[write.Source.Host][write.Source.Team].Intent
	sink.mu.Unlock()
	require.NotNil(t, intent, "the unresolved row must remain blocking when its abandonment cannot persist")
}

func TestSinkRecoveryCompletionSaveFailureKeepsIntentUnresolved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{sendErr: errors.New("response lost")}
	log := &flakyWriteLog{path: path}
	sink, err := NewSink(transport, log)
	require.NoError(t, err)
	require.Error(t, sink.Write(context.Background(), write))

	transport.rows = append(transport.rows, HistoryRow{
		ID: "written", Team: write.Team, From: write.From, To: write.To, Body: write.Body,
	})
	transport.sendErr = nil
	log.failOnSave = 2
	err = sink.Write(context.Background(), write)
	require.ErrorContains(t, err, "record completed relay write")
	assert.Equal(t, 1, transport.sendCount(), "history proved the write, so the failure is in completion persistence")
	sink.mu.Lock()
	intent := sink.state.Sources[write.Source.Host][write.Source.Team].Intent
	sink.mu.Unlock()
	require.NotNil(t, intent, "a completion that cannot persist still blocks later rows")
}

func TestSinkResendsWhenEmptyBaselineHistoryHasOnlyUnprovenPartialPage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{sendErr: errors.New("response lost")}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))

	transport.rows = []HistoryRow{{ID: "other", Team: write.Team, From: "someone", To: "orch", Body: "other"}}
	transport.sendErr = nil
	require.NoError(t, sink.Write(context.Background(), write))
	assert.Equal(t, 2, transport.sendCount(),
		"a partial page without the exact tuple is no proof when the original baseline was empty")
}

func TestSinkResendsWhenBaselineIsAbsentBecauseHistoryIsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{
		sendErr: errors.New("response lost"),
		rows:    []HistoryRow{{ID: "baseline", Team: write.Team, From: "someone", To: "orch", Body: "before"}},
	}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))

	transport.rows = nil
	transport.sendErr = nil
	require.NoError(t, sink.Write(context.Background(), write))
	assert.Equal(t, 2, transport.sendCount(), "an empty history cannot prove either the write or its baseline")
}

func TestLazySinkConstructsOnceAndCachesFailure(t *testing.T) {
	calls := 0
	transport := &fakeTransport{}
	lazy := NewLazySink(func() (*Sink, error) {
		calls++
		return NewFileSink(filepath.Join(t.TempDir(), "relay-writes.json"), transport)
	})
	require.NoError(t, lazy.Write(context.Background(), validWrite()))
	require.NoError(t, lazy.Write(context.Background(), validWrite()))
	assert.Equal(t, 1, calls)

	failures := 0
	broken := NewLazySink(func() (*Sink, error) {
		failures++
		return nil, errors.New("corrupt state")
	})
	require.ErrorContains(t, broken.Write(context.Background(), validWrite()), "corrupt state")
	require.ErrorContains(t, broken.Write(context.Background(), validWrite()), "corrupt state")
	assert.Equal(t, 1, failures)
}
