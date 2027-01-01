package relay

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	membersErr   error
	messagesErr  error
	sendErr      error
	messagesFunc func(beforeID string, limit int) ([]HistoryRow, error)
	members      []string
	rows         []HistoryRow
	sends        []HistoryRow
	mu           sync.Mutex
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
	if f.messagesFunc != nil {
		return f.messagesFunc(beforeID, limit)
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

func TestPublisherDeliversExactlyMaximumBody(t *testing.T) {
	base := publisherRow("row-1", "base")
	row := publisherRow("row-2", strings.Repeat("x", MaxBodyBytes))
	outbox := &fakeOutbox{rows: []HistoryRow{base, row}}
	store := &memoryCursorStore{}
	seedPublisherCursor(store, base)
	transport := &fakeRelayTransport{}
	publisher := newTestPublisher(t, outbox, store, transport)

	require.NoError(t, publisher.PublishPending(context.Background()))
	delivered := transport.delivered()
	require.Len(t, delivered, 1)
	assert.False(t, delivered[0].Row.BodyOversized)
	assert.Len(t, delivered[0].Row.Body, MaxBodyBytes)
}

func TestPublisherOmitsOversizedBodyAndKeepsOriginalFingerprint(t *testing.T) {
	base := publisherRow("row-1", "base")
	oversized := publisherRow("row-2", strings.Repeat("x", MaxBodyBytes+1))
	after := publisherRow("row-3", "after")
	outbox := &fakeOutbox{rows: []HistoryRow{base, oversized, after}}
	store := &memoryCursorStore{}
	seedPublisherCursor(store, base)
	transport := &fakeRelayTransport{}
	publisher := newTestPublisher(t, outbox, store, transport)

	require.NoError(t, publisher.PublishPending(context.Background()))
	delivered := transport.delivered()
	require.Len(t, delivered, 2)
	assert.Equal(t, oversized.ID, delivered[0].Row.ID)
	assert.Equal(t, oversized.Team, delivered[0].Row.Team)
	assert.Equal(t, oversized.From, delivered[0].Row.From)
	assert.Equal(t, oversized.To, delivered[0].Row.To)
	assert.True(t, delivered[0].Row.BodyOversized)
	assert.Empty(t, delivered[0].Row.Body)
	assert.Equal(t, after.ID, delivered[1].Row.ID)
	assert.False(t, delivered[1].Row.BodyOversized)
	assert.Equal(t, after.Body, delivered[1].Row.Body)
	assert.Equal(t, "row-3", store.current().RowID)
	require.Len(t, store.saves, 2)
	assert.Equal(
		t, RowFingerprint(oversized), store.saves[0].RowHash,
		"the cursor hash covers the original oversized body",
	)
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

func TestPublisherConstructorValidationAndDefaults(t *testing.T) {
	outbox := &fakeOutbox{}
	store := &memoryCursorStore{}
	transport := &fakeRelayTransport{}
	_, err := NewPublisher(PublisherConfig{
		Team: "bad/team", Outbox: outbox, Writer: outbox, Transport: transport, Store: store,
	})
	require.Error(t, err)
	_, err = NewPublisher(PublisherConfig{Team: "panemux"})
	require.ErrorContains(t, err, "requires outbox, writer, transport, and cursor store")

	publisher, err := NewPublisher(PublisherConfig{
		Team: "panemux", Outbox: outbox, Writer: outbox, Transport: transport, Store: store,
	})
	require.NoError(t, err)
	assert.Equal(t, RealClock, publisher.clock)
	assert.Equal(t, defaultPublisherPageSize, publisher.pageSize)
	assert.Equal(t, defaultPublisherInterval, publisher.interval)
}

func TestPublisherRunPublishesUntilContextEnds(t *testing.T) {
	outbox := &fakeOutbox{}
	store := &memoryCursorStore{
		snapshot: CursorSnapshot{Team: "panemux", EmptyHistory: true}, present: true,
	}
	transport := &fakeRelayTransport{}
	clock := newManualClock()
	publisher, err := NewPublisher(PublisherConfig{
		Team: "panemux", Outbox: outbox, Writer: outbox, Transport: transport, Store: store,
		Clock: clock, PageSize: 3, Interval: time.Millisecond,
	})
	require.NoError(t, err)
	published := make(chan struct{}, 4)
	outbox.messagesFunc = func(string, int) ([]HistoryRow, error) {
		published <- struct{}{}
		return nil, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- publisher.Run(ctx) }()

	select {
	case <-published:
	case <-time.After(time.Second):
		t.Fatal("publisher did not make its first pass")
	}
	require.Eventually(t, func() bool { return clock.timerCount() == 1 }, time.Second, time.Millisecond)
	clock.Advance(time.Millisecond)
	select {
	case <-published:
	case <-time.After(time.Second):
		t.Fatal("publisher did not make its interval pass")
	}
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
}

func TestPublisherRunReturnsPublishFailure(t *testing.T) {
	outbox := &fakeOutbox{membersErr: errors.New("roster unavailable")}
	publisher := newTestPublisher(t, outbox, &memoryCursorStore{}, &fakeRelayTransport{})
	require.ErrorContains(t, publisher.Run(context.Background()), "roster unavailable")
}

func TestPublisherReturnsInitialHistoryFailure(t *testing.T) {
	row := publisherRow("row-1", "one")
	outbox := &fakeOutbox{messagesErr: errors.New("history unavailable")}
	store := &memoryCursorStore{}
	seedPublisherCursor(store, row)
	publisher := newTestPublisher(t, outbox, store, &fakeRelayTransport{})
	require.ErrorContains(t, publisher.PublishPending(context.Background()), "history unavailable")
}

func TestPublisherReturnsRecoveryRosterFailure(t *testing.T) {
	row := publisherRow("row-1", "one")
	outbox := &fakeOutbox{membersErr: errors.New("roster unavailable")}
	store := &memoryCursorStore{}
	seedPublisherCursor(store, row)
	publisher := newTestPublisher(t, outbox, store, &fakeRelayTransport{})
	require.ErrorContains(t, publisher.PublishPending(context.Background()), "read relay recovery roster")
}

func TestPublisherReturnsPostRecoveryHistoryFailure(t *testing.T) {
	row := publisherRow("row-1", "one")
	calls := 0
	outbox := &fakeOutbox{members: []string{"alice"}}
	outbox.messagesFunc = func(string, int) ([]HistoryRow, error) {
		calls++
		switch calls {
		case 1:
			return nil, nil
		case 2:
			return []HistoryRow{row}, nil
		default:
			return nil, errors.New("post-recovery history unavailable")
		}
	}
	store := &memoryCursorStore{
		snapshot: CursorSnapshot{Team: "panemux", RowID: "missing", RowHash: "digest"}, present: true,
	}
	publisher := newTestPublisher(t, outbox, store, &fakeRelayTransport{})
	require.ErrorContains(t, publisher.PublishPending(context.Background()), "post-recovery history unavailable")
}

func TestPublisherFailsWhenRecoveredCursorIsAbsent(t *testing.T) {
	row := publisherRow("row-1", "one")
	calls := 0
	outbox := &fakeOutbox{members: []string{"alice"}}
	outbox.messagesFunc = func(string, int) ([]HistoryRow, error) {
		calls++
		if calls == 2 {
			return []HistoryRow{row}, nil
		}
		return nil, nil
	}
	store := &memoryCursorStore{
		snapshot: CursorSnapshot{Team: "panemux", RowID: "missing", RowHash: "digest"}, present: true,
	}
	publisher := newTestPublisher(t, outbox, store, &fakeRelayTransport{})
	require.ErrorContains(t, publisher.PublishPending(context.Background()), "recovered cursor is absent")
}

func TestPublisherCanceledBeforeDelivery(t *testing.T) {
	rows := []HistoryRow{publisherRow("row-1", "one"), publisherRow("row-2", "two")}
	outbox := &fakeOutbox{rows: rows}
	store := &memoryCursorStore{}
	seedPublisherCursor(store, rows[0])
	publisher := newTestPublisher(t, outbox, store, &fakeRelayTransport{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, publisher.PublishPending(ctx), context.Canceled)
	assert.Empty(t, transportDeliveries(publisher.transport))
}

func transportDeliveries(transport RelayTransport) []OutgoingRow {
	fake, ok := transport.(*fakeRelayTransport)
	if !ok {
		return nil
	}
	return fake.delivered()
}

func TestPublisherReturnsCursorSaveFailureAfterAck(t *testing.T) {
	rows := []HistoryRow{publisherRow("row-1", "one"), publisherRow("row-2", "two")}
	outbox := &fakeOutbox{rows: rows}
	store := &memoryCursorStore{saveErr: errors.New("state unavailable")}
	seedPublisherCursor(store, rows[0])
	publisher := newTestPublisher(t, outbox, store, &fakeRelayTransport{})
	require.ErrorContains(t, publisher.PublishPending(context.Background()), "save relay outbox cursor")
}

func TestPublisherReturnsRecoveryPositionAndSaveFailures(t *testing.T) {
	t.Run("position", func(t *testing.T) {
		outbox := &fakeOutbox{members: []string{"alice"}, messagesErr: errors.New("position unavailable")}
		publisher := newTestPublisher(t, outbox, &memoryCursorStore{}, &fakeRelayTransport{})
		require.ErrorContains(t, publisher.PublishPending(context.Background()), "read relay recovery position")
	})
	t.Run("save", func(t *testing.T) {
		outbox := &fakeOutbox{members: []string{"alice"}}
		store := &memoryCursorStore{saveErr: errors.New("state unavailable")}
		publisher := newTestPublisher(t, outbox, store, &fakeRelayTransport{})
		require.ErrorContains(t, publisher.PublishPending(context.Background()), "save recovered relay outbox cursor")
	})
}

func TestPublisherEmptyHistoryPaginationStopsWhenFirstOlderPageIsEmpty(t *testing.T) {
	rows := []HistoryRow{
		publisherRow("row-1", "one"), publisherRow("row-2", "two"), publisherRow("row-3", "three"),
	}
	outbox := &fakeOutbox{rows: rows}
	store := &memoryCursorStore{
		snapshot: CursorSnapshot{Team: "panemux", EmptyHistory: true}, present: true,
	}
	transport := &fakeRelayTransport{}
	publisher := newTestPublisher(t, outbox, store, transport)
	require.NoError(t, publisher.PublishPending(context.Background()))
	require.Len(t, transport.delivered(), 3)
	assert.Equal(t, "row-1", transport.delivered()[0].Row.ID)
	assert.Equal(t, "row-3", transport.delivered()[2].Row.ID)
}

func TestPublisherEmptyHistoryPaginationStopsWhenOlderPagesEnd(t *testing.T) {
	rows := []HistoryRow{
		publisherRow("row-1", "one"), publisherRow("row-2", "two"), publisherRow("row-3", "three"),
		publisherRow("row-4", "four"), publisherRow("row-5", "five"), publisherRow("row-6", "six"),
		publisherRow("row-7", "seven"),
	}
	outbox := &fakeOutbox{rows: rows}
	store := &memoryCursorStore{
		snapshot: CursorSnapshot{Team: "panemux", EmptyHistory: true}, present: true,
	}
	transport := &fakeRelayTransport{}
	publisher := newTestPublisher(t, outbox, store, transport)
	require.NoError(t, publisher.PublishPending(context.Background()))
	require.Len(t, transport.delivered(), 7)
	assert.Equal(t, "row-1", transport.delivered()[0].Row.ID)
	assert.Equal(t, "row-7", transport.delivered()[6].Row.ID)
}

func TestPublisherEmptyHistoryPaginationReturnsReadFailure(t *testing.T) {
	rows := []HistoryRow{
		publisherRow("row-1", "one"), publisherRow("row-2", "two"), publisherRow("row-3", "three"),
	}
	outbox := &fakeOutbox{}
	outbox.messagesFunc = func(beforeID string, _ int) ([]HistoryRow, error) {
		if beforeID == "" {
			return rows, nil
		}
		return nil, errors.New("older page unavailable")
	}
	store := &memoryCursorStore{
		snapshot: CursorSnapshot{Team: "panemux", EmptyHistory: true}, present: true,
	}
	publisher := newTestPublisher(t, outbox, store, &fakeRelayTransport{})
	require.ErrorContains(t, publisher.PublishPending(context.Background()), "older page unavailable")
}

func TestPublisherCursorPaginationReturnsReadFailure(t *testing.T) {
	rows := []HistoryRow{
		publisherRow("row-1", "one"), publisherRow("row-2", "two"), publisherRow("row-3", "three"),
	}
	outbox := &fakeOutbox{}
	outbox.messagesFunc = func(beforeID string, _ int) ([]HistoryRow, error) {
		if beforeID == "" {
			return rows, nil
		}
		return nil, errors.New("older page unavailable")
	}
	store := &memoryCursorStore{
		snapshot: CursorSnapshot{Team: "panemux", RowID: "missing", RowHash: "digest"}, present: true,
	}
	publisher := newTestPublisher(t, outbox, store, &fakeRelayTransport{})
	require.ErrorContains(t, publisher.PublishPending(context.Background()), "older page unavailable")
}

func TestPublisherCursorPaginationRecoversWhenOlderPagesEnd(t *testing.T) {
	rows := []HistoryRow{
		publisherRow("row-1", "one"), publisherRow("row-2", "two"), publisherRow("row-3", "three"),
	}
	outbox := &fakeOutbox{members: []string{"alice"}, rows: rows}
	store := &memoryCursorStore{
		snapshot: CursorSnapshot{Team: "panemux", RowID: "missing", RowHash: "digest"}, present: true,
	}
	publisher := newTestPublisher(t, outbox, store, &fakeRelayTransport{})
	require.NoError(t, publisher.PublishPending(context.Background()))
	assert.Equal(t, "row-3", store.current().RowID)
}

func TestPublisherOlderPageRejectsEmptyAnchorAndNoProgress(t *testing.T) {
	outbox := &fakeOutbox{}
	publisher := newTestPublisher(t, outbox, &memoryCursorStore{}, &fakeRelayTransport{})
	_, err := publisher.olderPage(context.Background(), []HistoryRow{{ID: ""}})
	require.ErrorContains(t, err, "empty id")

	outbox.messagesErr = errors.New("page unavailable")
	_, err = publisher.olderPage(context.Background(), []HistoryRow{{ID: "row-1"}})
	require.ErrorContains(t, err, "page unavailable")

	outbox.messagesErr = nil
	outbox.messagesFunc = func(beforeID string, _ int) ([]HistoryRow, error) {
		return []HistoryRow{{ID: beforeID}}, nil
	}
	_, err = publisher.olderPage(context.Background(), []HistoryRow{{ID: "row-1"}})
	require.ErrorContains(t, err, "no backward progress")
}

func TestPublisherEmptyHistoryPaginationStopsOnPartialOlderPage(t *testing.T) {
	rows := []HistoryRow{
		publisherRow("row-1", "one"), publisherRow("row-2", "two"),
		publisherRow("row-3", "three"), publisherRow("row-4", "four"),
	}
	outbox := &fakeOutbox{rows: rows}
	store := &memoryCursorStore{
		snapshot: CursorSnapshot{Team: "panemux", EmptyHistory: true}, present: true,
	}
	transport := &fakeRelayTransport{}
	publisher := newTestPublisher(t, outbox, store, transport)
	require.NoError(t, publisher.PublishPending(context.Background()))
	require.Len(t, transport.delivered(), 4)
	assert.Equal(t, "row-1", transport.delivered()[0].Row.ID)
	assert.Equal(t, "row-4", transport.delivered()[3].Row.ID)
}
