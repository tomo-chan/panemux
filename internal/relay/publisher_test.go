package relay

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type memoryCursorStore struct {
	loadErr  error
	saveErr  error
	snapshot CursorSnapshot
	saves    []CursorSnapshot
	mu       sync.Mutex
	present  bool
}

func (s *memoryCursorStore) Load() (CursorSnapshot, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot, s.present, s.loadErr
}

func (s *memoryCursorStore) Save(snapshot CursorSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return s.saveErr
	}
	s.snapshot = snapshot
	s.present = true
	s.saves = append(s.saves, snapshot)
	return nil
}

func (s *memoryCursorStore) current() CursorSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot
}

type fakeOutbox struct {
	membersErr  error
	messagesErr error
	sendErr     error
	members     []string
	rows        []HistoryRow
	sends       []HistoryRow
	mu          sync.Mutex
}

func (f *fakeOutbox) Members(context.Context, string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.membersErr != nil {
		return nil, f.membersErr
	}
	return append([]string(nil), f.members...), nil
}

func (f *fakeOutbox) Send(_ context.Context, team, from, to, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		return f.sendErr
	}
	f.sends = append(f.sends, HistoryRow{Team: team, From: from, To: to, Body: body})
	return nil
}

func (f *fakeOutbox) Messages(_ context.Context, _ string, beforeID string, limit int) ([]HistoryRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.messagesErr != nil {
		return nil, f.messagesErr
	}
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

func (f *fakeOutbox) add(row HistoryRow) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = append(f.rows, row)
}

type fakeRelayTransport struct {
	deliverErr error
	rows       []OutgoingRow
	mu         sync.Mutex
}

func (f *fakeRelayTransport) Deliver(_ context.Context, row OutgoingRow) (Ack, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = append(f.rows, row)
	if f.deliverErr != nil {
		return Ack{}, f.deliverErr
	}
	return Ack{Seq: row.Seq, RowID: row.Row.ID, Outcome: OutcomeDelivered}, nil
}

func (f *fakeRelayTransport) delivered() []OutgoingRow {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]OutgoingRow(nil), f.rows...)
}

func publisherRow(id, body string) HistoryRow {
	return HistoryRow{
		At: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC), ID: id, Team: "panemux",
		From: "worker", To: "orch@ssh:dev", Body: body,
	}
}

func newTestPublisher(
	t *testing.T, outbox *fakeOutbox, store *memoryCursorStore, transport *fakeRelayTransport,
) *Publisher {
	t.Helper()
	publisher, err := NewPublisher(PublisherConfig{
		Team: "panemux", Outbox: outbox, Writer: outbox, Transport: transport, Store: store,
		PageSize: 3, Interval: time.Millisecond,
	})
	require.NoError(t, err)
	return publisher
}

func seedPublisherCursor(store *memoryCursorStore, row HistoryRow) {
	store.snapshot = CursorSnapshot{Team: "panemux", RowID: row.ID, RowHash: RowFingerprint(row)}
	store.present = true
}

func TestPublisherInitializesAtNewestRowAndNotifiesRoster(t *testing.T) {
	outbox := &fakeOutbox{members: []string{"alice", "bob"}, rows: []HistoryRow{publisherRow("row-1", "old")}}
	store := &memoryCursorStore{}
	transport := &fakeRelayTransport{}
	publisher := newTestPublisher(t, outbox, store, transport)

	require.NoError(t, publisher.PublishPending(context.Background()))
	assert.Empty(t, transport.delivered(), "rows already visible before initialization are not relayed")
	assert.Len(t, outbox.sends, 2)
	for i, member := range []string{"alice", "bob"} {
		assert.Equal(t, SystemID, outbox.sends[i].From)
		assert.Equal(t, member, outbox.sends[i].To)
		assert.Contains(t, outbox.sends[i].Body, "receive position")
		assert.Contains(t, outbox.sends[i].Body, "panemux")
	}
	current := store.current()
	assert.Equal(t, "row-1", current.RowID)
	assert.Equal(t, RowFingerprint(outbox.rows[0]), current.RowHash)
	assert.False(t, current.EmptyHistory)
}

func TestPublisherDeliversBacklogAcrossBackwardPagesInSourceOrder(t *testing.T) {
	rows := []HistoryRow{
		publisherRow("row-1", "one"), publisherRow("row-2", "two"), publisherRow("row-3", "three"),
		publisherRow("row-4", "four"), publisherRow("row-5", "five"), publisherRow("row-6", "six"),
		publisherRow("row-7", "seven"),
	}
	outbox := &fakeOutbox{rows: rows}
	store := &memoryCursorStore{}
	seedPublisherCursor(store, rows[1])
	transport := &fakeRelayTransport{}
	publisher := newTestPublisher(t, outbox, store, transport)

	require.NoError(t, publisher.PublishPending(context.Background()))
	delivered := transport.delivered()
	require.Len(t, delivered, 5)
	for i, want := range []string{"row-3", "row-4", "row-5", "row-6", "row-7"} {
		assert.Equal(t, want, delivered[i].Row.ID)
		assert.Equal(t, uint64(i+1), delivered[i].Seq)
	}
	assert.Equal(t, "row-7", store.current().RowID)
}

func TestPublisherStopsAtTransportFailureBeforeCursorAdvance(t *testing.T) {
	rows := []HistoryRow{publisherRow("row-1", "one"), publisherRow("row-2", "two"), publisherRow("row-3", "three")}
	outbox := &fakeOutbox{rows: rows}
	store := &memoryCursorStore{}
	seedPublisherCursor(store, rows[0])
	transport := &fakeRelayTransport{deliverErr: errors.New("stream closed")}
	publisher := newTestPublisher(t, outbox, store, transport)

	err := publisher.PublishPending(context.Background())
	require.ErrorContains(t, err, "stream closed")
	assert.Equal(t, "row-1", store.current().RowID, "an unacked row must remain the cursor")
	require.Len(t, transport.delivered(), 1, "the next row is not sent while the first is unacked")
}

func TestPublisherRejectsMismatchedAckWithoutSavingCursor(t *testing.T) {
	rows := []HistoryRow{publisherRow("row-1", "one"), publisherRow("row-2", "two")}
	outbox := &fakeOutbox{rows: rows}
	store := &memoryCursorStore{}
	seedPublisherCursor(store, rows[0])
	transport := &fakeRelayTransport{}
	publisher := newTestPublisher(t, outbox, store, transport)
	transport.deliverErr = nil
	// Deliberately corrupt the ack by using a transport implementation whose
	// response does not match the row it was given.
	bad := ackFuncTransport(func(row OutgoingRow) Ack { return Ack{Seq: row.Seq, RowID: "other"} })
	publisher.transport = bad

	require.ErrorContains(t, publisher.PublishPending(context.Background()), "mismatched ack")
	assert.Equal(t, "row-1", store.current().RowID)
}

type ackFuncTransport func(OutgoingRow) Ack

func (f ackFuncTransport) Deliver(_ context.Context, row OutgoingRow) (Ack, error) {
	return f(row), nil
}

func TestPublisherRecoversWhenCursorRowIsMissing(t *testing.T) {
	rows := []HistoryRow{publisherRow("new-1", "one"), publisherRow("new-2", "two")}
	outbox := &fakeOutbox{members: []string{"alice"}, rows: rows}
	store := &memoryCursorStore{
		snapshot: CursorSnapshot{Team: "panemux", RowID: "missing", RowHash: "digest"}, present: true,
	}
	transport := &fakeRelayTransport{}
	publisher := newTestPublisher(t, outbox, store, transport)

	require.NoError(t, publisher.PublishPending(context.Background()))
	assert.Empty(t, transport.delivered(), "recovery starts after the newest visible row")
	assert.Equal(t, "new-2", store.current().RowID)
	require.Len(t, outbox.sends, 1)
	assert.Contains(t, outbox.sends[0].Body, "no longer matches")
}

func TestPublisherRecoversWhenFingerprintDoesNotMatch(t *testing.T) {
	original := publisherRow("row-1", "original")
	changed := original
	changed.Body = "changed"
	outbox := &fakeOutbox{members: []string{"alice"}, rows: []HistoryRow{changed}}
	store := &memoryCursorStore{}
	seedPublisherCursor(store, original)
	transport := &fakeRelayTransport{}
	publisher := newTestPublisher(t, outbox, store, transport)

	require.NoError(t, publisher.PublishPending(context.Background()))
	assert.Empty(t, transport.delivered())
	assert.Equal(t, RowFingerprint(changed), store.current().RowHash)
	assert.Len(t, outbox.sends, 1)
}

func TestPublisherEmptyHistoryCursorPublishesFirstLaterRow(t *testing.T) {
	outbox := &fakeOutbox{members: []string{"alice"}}
	store := &memoryCursorStore{}
	transport := &fakeRelayTransport{}
	publisher := newTestPublisher(t, outbox, store, transport)

	require.NoError(t, publisher.PublishPending(context.Background()))
	assert.True(t, store.current().EmptyHistory)
	outbox.add(publisherRow("row-1", "new"))
	require.NoError(t, publisher.PublishPending(context.Background()))
	delivered := transport.delivered()
	require.Len(t, delivered, 1)
	assert.Equal(t, "row-1", delivered[0].Row.ID)
	assert.Equal(t, "row-1", store.current().RowID)
}

func TestPublisherRecoveryNotificationFailureLeavesResetUnsaved(t *testing.T) {
	outbox := &fakeOutbox{
		members: []string{"alice"},
		rows:    []HistoryRow{publisherRow("row-1", "old")},
		sendErr: errors.New("send failed"),
	}
	store := &memoryCursorStore{}
	publisher := newTestPublisher(t, outbox, store, &fakeRelayTransport{})

	require.ErrorContains(t, publisher.PublishPending(context.Background()), "notify relay cursor recovery")
	assert.False(t, store.present, "a failed notification must not persist the recovery cursor")
}

func TestPublisherCorruptOrForeignTeamCursorUsesRecoveryPath(t *testing.T) {
	outbox := &fakeOutbox{members: []string{"alice"}, rows: []HistoryRow{publisherRow("row-1", "old")}}
	for _, test := range []struct {
		loadErr  error
		name     string
		snapshot CursorSnapshot
	}{
		{name: "load error", loadErr: errors.New("corrupt json")},
		{name: "team mismatch", snapshot: CursorSnapshot{Team: "other", RowID: "row", RowHash: "hash"}},
		{name: "malformed", snapshot: CursorSnapshot{Team: "panemux"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := &memoryCursorStore{snapshot: test.snapshot, present: true, loadErr: test.loadErr}
			publisher := newTestPublisher(t, outbox, store, &fakeRelayTransport{})
			require.NoError(t, publisher.PublishPending(context.Background()))
			assert.Equal(t, "row-1", store.current().RowID)
		})
	}
}

func TestRowFingerprintUsesCanonicalBodyAndUTCTime(t *testing.T) {
	at := time.Date(2026, 12, 31, 21, 0, 0, 0, time.FixedZone("offset", 9*3600))
	base := HistoryRow{At: at, Team: "panemux", From: "a", To: "b", Body: "payload"}
	withLF := base
	withLF.Body = "payload\n\n"
	assert.Equal(t, RowFingerprint(base), RowFingerprint(withLF))
	utc := base
	utc.At = at.UTC()
	assert.Equal(t, RowFingerprint(base), RowFingerprint(utc))
	changed := base
	changed.Body = "other"
	assert.NotEqual(t, RowFingerprint(base), RowFingerprint(changed))
}
