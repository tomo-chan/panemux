package relay

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

func TestSinkSuppressesDuplicateAcrossRestartAndKeepsOnlyHeadRow(t *testing.T) {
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
	assert.NotContains(t, string(log), "row-1", "only the newest written row is retained")
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
}

func TestSinkRejectsConflictingReuseOfSourceRowID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	transport := &fakeTransport{}
	write := validWrite()
	sink := newTestSink(t, path, transport)
	require.NoError(t, sink.Write(context.Background(), write))

	conflicting := write
	conflicting.Body = "different"
	err := sink.Write(context.Background(), conflicting)
	require.Error(t, err)
	assert.Equal(t, 1, transport.sendCount(), "a reused row ID must never write different content")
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

func TestSinkRejectsOutOfOrderWriteWhileIntentIsUnresolved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	write := validWrite()
	transport := &fakeTransport{sendErr: errors.New("response lost")}
	sink := newTestSink(t, path, transport)
	require.Error(t, sink.Write(context.Background(), write))

	next := write
	next.Source.RowID = "row-2"
	err := sink.Write(context.Background(), next)
	require.ErrorContains(t, err, "out of order")
	assert.Equal(t, 1, transport.sendCount())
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
