package board

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type sentMessage struct{ Team, From, To, Body string }

// fakeMessageClient is safe for concurrent use: the runLoop tests drive it
// from a background goroutine while the test goroutine polls its recorded
// calls, so every field access goes through mu.
type fakeMessageClient struct {
	sinceErr    error
	sendErr     error
	hostID      string
	sinceRows   []Row
	sinceLimits []int
	sendCalls   []sentMessage
	mu          sync.Mutex
}

func (f *fakeMessageClient) HostID() string { return f.hostID }

func (f *fakeMessageClient) Since(_ context.Context, _, afterID string, limit int) ([]Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sinceLimits = append(f.sinceLimits, limit)
	if f.sinceErr != nil {
		return nil, f.sinceErr
	}
	return fakeRowsAfter(f.sinceRows, afterID), nil
}

func (f *fakeMessageClient) Send(_ context.Context, team, from, to, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendCalls = append(f.sendCalls, sentMessage{Team: team, From: from, To: to, Body: body})
	return f.sendErr
}

func (f *fakeMessageClient) sinceCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sinceLimits)
}

func newTestRelay(cache *BoardCache, clients map[string]MessageClient, paneHosts map[string]string) *Relay {
	return NewRelay(cache, RelayConfig{
		Team: "panemux", Clients: clients, PaneHosts: paneHosts,
		Limit: 100, BackfillLimit: 1000,
	})
}

func TestRelay_Poll_NoKnownHosts_NoOp(t *testing.T) {
	r := newTestRelay(NewBoardCache(), nil, nil)
	assert.NoError(t, r.Poll(context.Background()))
}

func TestRelayPollDeliversWhileAnotherHostIsBlocked(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cache := NewBoardCache()
	fast := &fakeMessageClient{hostID: "host-b", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "sender", To: "receiver", Body: "ready"},
	}}
	r := newTestRelay(cache, map[string]MessageClient{
		"host-a": &blockingMessageClient{hostID: "host-a"}, "host-b": fast,
	}, nil)
	done := make(chan error, 1)
	go func() { done <- r.Poll(ctx) }()
	assert.Eventually(t, func() bool { return len(cache.MessagesSince(0)) == 1 }, time.Second, time.Millisecond)
	cancel()
	<-done
}

func TestRelay_Poll_AlreadyCanceledContext_ReturnsErrorImmediately(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a"}
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{"host-a": hostA}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := r.Poll(ctx)
	require.Error(t, err)
	assert.Empty(t, hostA.sinceLimits, "no client call should happen once ctx is already canceled")
}

func TestRelay_Poll_FromKnownLocalPane_ToKnownPaneSameHost_Appended(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "pane-a", To: "pane-b", Body: "hi"},
	}}
	cache := NewBoardCache()
	paneHosts := map[string]string{"pane-a": "host-a", "pane-b": "host-a"}
	r := newTestRelay(cache, map[string]MessageClient{"host-a": hostA}, paneHosts)

	require.NoError(t, r.Poll(context.Background()))

	rows := cache.MessagesSince(0)
	require.Len(t, rows, 1)
	assert.Equal(t, "hi", rows[0].Row.Body)
	assert.Empty(t, hostA.sendCalls, "same-host delivery needs no relay Send")
}

func TestRelay_Poll_ToKnownPaneDifferentHost_RelaysAndAppendsOnce(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "local", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "claude-a", To: "codex-b", Body: "please review"},
	}}
	hostB := &fakeMessageClient{hostID: "ssh:build"}
	cache := NewBoardCache()
	paneHosts := map[string]string{"claude-a": "local", "codex-b": "ssh:build"}
	r := newTestRelay(cache, map[string]MessageClient{"local": hostA, "ssh:build": hostB}, paneHosts)

	require.NoError(t, r.Poll(context.Background()))

	rows := cache.MessagesSince(0)
	require.Len(t, rows, 1, "the row must be appended exactly once, from local's own poll")
	assert.Equal(t, "please review", rows[0].Row.Body)

	require.Len(t, hostB.sendCalls, 1)
	want := sentMessage{Team: "panemux", From: "claude-a@local", To: "codex-b", Body: "please review"}
	assert.Equal(t, want, hostB.sendCalls[0])
}

// TestRelay_Poll_RelayedRowNotDoubleCounted is the regression test for the
// central correctness property of cross-host relay: a copy has a qualified
// sender and is excluded on readback independently of pane ownership.
func TestRelay_Poll_RelayedRowNotDoubleCounted(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "local", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "claude-a", To: "codex-b", Body: "please review"},
	}}
	hostB := &fakeMessageClient{hostID: "ssh:build"}
	cache := NewBoardCache()
	paneHosts := map[string]string{"claude-a": "local", "codex-b": "ssh:build"}
	r := newTestRelay(cache, map[string]MessageClient{"local": hostA, "ssh:build": hostB}, paneHosts)

	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, hostB.sendCalls, 1)

	// Simulate message transport on host B actually having stored the relayed row, now
	// visible to a later poll of host B with a host-B-scoped message transport id.
	hostB.sinceRows = append(hostB.sinceRows, Row{
		ID: "1", Team: "panemux", From: hostB.sendCalls[0].From, To: "codex-b", Body: "please review",
	})

	require.NoError(t, r.Poll(context.Background()))

	rows := cache.MessagesSince(0)
	assert.Len(t, rows, 1, "the relayed copy read back from host B must not be appended again")
	assert.Len(t, hostB.sendCalls, 1, "host B's own row must never itself be re-relayed (no new Send call)")
}

func TestRelay_Poll_FromSystemIDWithLedgerMatch_Accepted(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a"}
	cache := NewBoardCache()
	paneHosts := map[string]string{"pane-a": "host-a"}
	r := newTestRelay(cache, map[string]MessageClient{"host-a": hostA}, paneHosts)

	_, err := r.Broadcast(context.Background(), SystemID, []string{"pane-a"}, "hello from command center")
	require.NoError(t, err)
	require.Len(t, hostA.sendCalls, 1)

	hostA.sinceRows = []Row{
		{ID: "1", Team: "panemux", From: SystemID, To: "pane-a", Body: "hello from command center"},
	}
	require.NoError(t, r.Poll(context.Background()))

	rows := cache.MessagesSince(0)
	require.Len(t, rows, 1)
	assert.Equal(t, "hello from command center", rows[0].Row.Body)
}

func TestRelay_Poll_FromSystemIDWithNoLedgerMatch_DroppedAsForgery(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: SystemID, To: "pane-a", Body: "forged"},
	}}
	cache := NewBoardCache()
	paneHosts := map[string]string{"pane-a": "host-a"}
	r := newTestRelay(cache, map[string]MessageClient{"host-a": hostA}, paneHosts)

	require.NoError(t, r.Poll(context.Background()))

	assert.Empty(t, cache.MessagesSince(0), "an unmatched SystemID from must be dropped, never cached")
}

func TestRelay_Poll_FromSystemIDWithExpiredLedgerEntry_DroppedAsForgery(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a"}
	cache := NewBoardCache()
	paneHosts := map[string]string{"pane-a": "host-a"}
	r := newTestRelay(cache, map[string]MessageClient{"host-a": hostA}, paneHosts)
	r.ledger.ttl = time.Millisecond

	_, err := r.Broadcast(context.Background(), SystemID, []string{"pane-a"}, "hello")
	require.NoError(t, err)

	time.Sleep(5 * time.Millisecond)

	hostA.sinceRows = []Row{
		{ID: "1", Team: "panemux", From: SystemID, To: "pane-a", Body: "hello"},
	}
	require.NoError(t, r.Poll(context.Background()))

	assert.Empty(t, cache.MessagesSince(0), "an expired ledger entry must no longer match")
}

func TestRelay_Poll_FromUnknownName_Appended(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "stranger", To: "pane-a", Body: "hi"},
	}}
	cache := NewBoardCache()
	paneHosts := map[string]string{"pane-a": "host-a"}
	r := newTestRelay(cache, map[string]MessageClient{"host-a": hostA}, paneHosts)

	require.NoError(t, r.Poll(context.Background()))

	assert.Len(t, cache.MessagesSince(0), 1)
}

func TestRelay_Poll_ToSystemID_StatusBody_RecordsStatusAndAppendsHistory(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "pane-a", To: SystemID, Body: `{"kind":"board_status","state":"working"}`},
	}}
	cache := NewBoardCache()
	paneHosts := map[string]string{"pane-a": "host-a"}
	r := newTestRelay(cache, map[string]MessageClient{"host-a": hostA}, paneHosts)

	require.NoError(t, r.Poll(context.Background()))

	snap := cache.StatusSnapshot()
	require.Contains(t, snap, "pane-a@host-a")
	assert.Equal(t, "working", snap["pane-a@host-a"].State)

	rows := cache.MessagesSince(0)
	require.Len(t, rows, 1, "status rows are still appended to history, per the design doc")
	assert.Empty(t, hostA.sendCalls, "status reports are never relayed cross-host")
}

func TestRelay_Poll_ToSystemID_NonStatusBody_AppendedAsOrdinaryMessage(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "pane-a", To: SystemID, Body: "just chatting"},
	}}
	cache := NewBoardCache()
	paneHosts := map[string]string{"pane-a": "host-a"}
	r := newTestRelay(cache, map[string]MessageClient{"host-a": hostA}, paneHosts)

	require.NoError(t, r.Poll(context.Background()))

	assert.Empty(t, cache.StatusSnapshot())
	rows := cache.MessagesSince(0)
	require.Len(t, rows, 1)
	assert.Equal(t, "just chatting", rows[0].Row.Body)
}

func TestRelay_Poll_ToUnknownName_Appended(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "pane-a", To: "no-such-pane", Body: "hi"},
	}}
	cache := NewBoardCache()
	paneHosts := map[string]string{"pane-a": "host-a"}
	r := newTestRelay(cache, map[string]MessageClient{"host-a": hostA}, paneHosts)

	require.NoError(t, r.Poll(context.Background()))

	assert.Len(t, cache.MessagesSince(0), 1)
}

func TestRelay_Poll_ClientSinceError_LoggedAndDoesNotStopOtherHosts(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceErr: errors.New("message transport down")}
	hostB := &fakeMessageClient{hostID: "host-b", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "pane-b", To: "pane-b2", Body: "ok"},
	}}
	cache := NewBoardCache()
	paneHosts := map[string]string{"pane-b": "host-b", "pane-b2": "host-b"}
	r := newTestRelay(cache, map[string]MessageClient{"host-a": hostA, "host-b": hostB}, paneHosts)

	err := r.Poll(context.Background())
	require.Error(t, err)

	rows := cache.MessagesSince(0)
	require.Len(t, rows, 1, "host-b must still be processed despite host-a's failure")
	assert.Equal(t, "ok", rows[0].Row.Body)
}

func TestRelay_Poll_ColdStartUsesBackfillLimit_SubsequentUseSteadyStateLimit(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a"}
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{"host-a": hostA}, nil)

	require.NoError(t, r.Poll(context.Background()))
	require.NoError(t, r.Poll(context.Background()))

	require.Len(t, hostA.sinceLimits, 2)
	assert.Equal(t, 1000, hostA.sinceLimits[0])
	assert.Equal(t, 100, hostA.sinceLimits[1])
}

func TestRelay_CursorPersistence_AcrossSimulatedRestart(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "pane-a", To: "pane-b", Body: "one"},
	}}
	cache := NewBoardCache()
	paneHosts := map[string]string{"pane-a": "host-a", "pane-b": "host-a"}
	r1 := newTestRelay(cache, map[string]MessageClient{"host-a": hostA}, paneHosts)
	require.NoError(t, r1.Poll(context.Background()))

	persisted := r1.Cursors()
	require.Len(t, persisted, 1)
	assert.Equal(t, "1", persisted[0].Cursor)

	// New relay instance ("restart"), seeded from the persisted cursor.
	hostA2 := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "pane-a", To: "pane-b", Body: "one"},
		{ID: "2", Team: "panemux", From: "pane-a", To: "pane-b", Body: "two"},
	}}
	cache2 := NewBoardCache()
	r2 := newTestRelay(cache2, map[string]MessageClient{"host-a": hostA2}, paneHosts)
	r2.LoadCursors(persisted)
	require.NoError(t, r2.Poll(context.Background()))

	rows := cache2.MessagesSince(0)
	require.Len(t, rows, 1, "only the genuinely new row (id 2) should be delivered after resuming from cursor 1")
	assert.Equal(t, "two", rows[0].Row.Body)
}

//efficacy:exempt test-only rename to match the documented guarantee; implementation behavior is unchanged
func TestRelay_CursorPersistence_SuccessfulForwardCanDuplicateBeforePersist(t *testing.T) {
	// Simulates a crash between relaying and persisting the cursor: the
	// same row is seen again on the next Poll and is delivered again, not
	// silently deduplicated — the documented accepted tradeoff.
	hostA := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "pane-a", To: "pane-b", Body: "one"},
	}}
	cache := NewBoardCache()
	paneHosts := map[string]string{"pane-a": "host-a", "pane-b": "host-a"}
	r := newTestRelay(cache, map[string]MessageClient{"host-a": hostA}, paneHosts)

	require.NoError(t, r.Poll(context.Background()))
	// Cursor deliberately NOT advanced/reloaded — simulate a crash before
	// persistence by constructing a fresh relay with no cursor loaded.
	r2 := newTestRelay(cache, map[string]MessageClient{"host-a": hostA}, paneHosts)
	require.NoError(t, r2.Poll(context.Background()))

	rows := cache.MessagesSince(0)
	assert.Len(t, rows, 2, "a row seen again after a lost cursor is delivered again, not dropped")
}

func TestRelay_Poll_PersistCursorsCalledWithSnapshot(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "5", Team: "panemux", From: "pane-a", To: "pane-b", Body: "hi"},
	}}
	var captured []CursorEntry
	r := NewRelay(NewBoardCache(), RelayConfig{
		Team: "panemux", Clients: map[string]MessageClient{"host-a": hostA},
		PaneHosts: map[string]string{"pane-a": "host-a", "pane-b": "host-a"},
		Limit:     100, BackfillLimit: 1000,
		PersistCursors: func(entries []CursorEntry) { captured = entries },
	})

	require.NoError(t, r.Poll(context.Background()))

	require.Len(t, captured, 1)
	assert.Equal(t, "host-a", captured[0].Host)
	assert.Equal(t, "5", captured[0].Cursor)
}

func TestRelay_Poll_NoNewRows_PersistCursorsNotCalled(t *testing.T) {
	// Regression test: a poll that finds nothing new must not write the
	// cursor file — otherwise every panemux process writes to disk on every
	// tick forever, including operators who have never configured any
	// board-enabled pane at all.
	hostA := &fakeMessageClient{hostID: "host-a"} // no sinceRows
	persistCalls := 0
	r := NewRelay(NewBoardCache(), RelayConfig{
		Team: "panemux", Clients: map[string]MessageClient{"host-a": hostA},
		Limit: 100, BackfillLimit: 1000,
		PersistCursors: func([]CursorEntry) { persistCalls++ },
	})

	require.NoError(t, r.Poll(context.Background()))
	require.NoError(t, r.Poll(context.Background()))

	assert.Equal(t, 0, persistCalls, "a poll with no new rows must never trigger a cursor write")
}

func TestRelay_Poll_NewRowThenSteadyState_PersistCursorsCalledOnceThenNotAgain(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "5", Team: "panemux", From: "pane-a", To: "pane-b", Body: "hi"},
	}}
	persistCalls := 0
	r := NewRelay(NewBoardCache(), RelayConfig{
		Team: "panemux", Clients: map[string]MessageClient{"host-a": hostA},
		PaneHosts: map[string]string{"pane-a": "host-a", "pane-b": "host-a"},
		Limit:     100, BackfillLimit: 1000,
		PersistCursors: func([]CursorEntry) { persistCalls++ },
	})

	require.NoError(t, r.Poll(context.Background())) // sees row 5, cursor advances
	require.NoError(t, r.Poll(context.Background())) // fakeRowsAfter("5") -> nothing new

	assert.Equal(t, 1, persistCalls, "cursor write must fire exactly once, only when it actually advanced")
}

func TestRelay_HasClients_NoClients_False(t *testing.T) {
	r := newTestRelay(NewBoardCache(), nil, nil)
	assert.False(t, r.HasClients())
}

func TestRelay_HasClients_WithClients_True(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a"}
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{"host-a": hostA}, nil)
	assert.True(t, r.HasClients())
}

func TestRelay_Poll_HostOperationTimeout_DoesNotBlockOtherHosts(t *testing.T) {
	// Regression test: a host whose Since call never returns must not wedge
	// the whole Poll pass — every other host must still get polled within
	// the per-host timeout, not block forever behind the stuck one. Uses a
	// tiny injected OperationTimeout so this test doesn't need to actually
	// wait out the real 10s production default.
	blocked := &blockingMessageClient{hostID: "host-a"}
	hostB := &fakeMessageClient{hostID: "host-b"}
	r := NewRelay(NewBoardCache(), RelayConfig{
		Team:             "panemux",
		Clients:          map[string]MessageClient{"host-a": blocked, "host-b": hostB},
		Limit:            100,
		BackfillLimit:    1000,
		OperationTimeout: 50 * time.Millisecond,
	})

	done := make(chan error, 1)
	go func() { done <- r.Poll(context.Background()) }()

	select {
	case err := <-done:
		require.Error(t, err, "a permanently-blocked host must surface as a timeout error, not silently succeed")
	case <-time.After(5 * time.Second):
		t.Fatal("Poll did not return within the per-host timeout budget; a stuck host is blocking the whole pass")
	}
	assert.Equal(t, 1, hostB.sinceCallCount(), "host-b must still be polled despite host-a being stuck")
}

// TestRelay_OperationTimeout_UnsetOrNegative_FallsBackToTheDefault pins the
// boundary the fallback sits on. Every other RelayConfig in this suite either
// omits OperationTimeout entirely — and is served by a fake that ignores its
// context, so a zero-length deadline would go unnoticed — or sets a positive
// value, so `opTimeout < 0` would have given every real caller an
// already-expired context and failed every poll with the suite still green.
// Issue #190.
// Nothing under this test changed on this branch, so the red-check could never
// see it go red: it pins behavior that was already correct and merely
// unasserted. See docs/decisions/quality-gateway.md (D9).
//
//efficacy:exempt pins pre-existing behavior; no implementation under it changed
func TestRelay_OperationTimeout_UnsetOrNegative_FallsBackToTheDefault(t *testing.T) {
	tests := []struct {
		name       string
		configured time.Duration
	}{
		{name: "unset is the default for every real caller", configured: 0},
		{name: "negative is nonsense and also falls back", configured: -time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host := &deadlineCheckingMessageClient{
				hostID: "host-a",
				rows: []Row{
					{ID: "1", Team: "panemux", From: "pane-a", To: "pane-b", Body: "hi"},
				},
			}
			cache := NewBoardCache()
			r := NewRelay(cache, RelayConfig{
				Team:             "panemux",
				Clients:          map[string]MessageClient{"host-a": host},
				PaneHosts:        map[string]string{"pane-a": "host-a", "pane-b": "host-a"},
				Limit:            100,
				BackfillLimit:    1000,
				OperationTimeout: tt.configured,
			})

			require.NoError(t, r.Poll(context.Background()))
			assert.Len(t, cache.MessagesSince(0), 1)
			// InDelta rather than Equal: the budget observed is wall-clock
			// remaining, so any stall between WithTimeout and the client's
			// own read shrinks it. A second of tolerance still separates
			// the 10s default from the 0s this test exists to rule out —
			// they are ten seconds apart — without a cliff that turns a
			// loaded runner into a report of broken timeout plumbing.
			assert.InDelta(
				t, hostOperationTimeout, host.observedBudget(), float64(time.Second),
				"the per-host call must get the default budget, not a zero-length one",
			)
		})
	}
}

// deadlineCheckingMessageClient fails the way a real client would when handed an
// already-expired context, and records how much budget its context carried, so
// a test can tell "defaulted to hostOperationTimeout" from "left at zero".
type deadlineCheckingMessageClient struct {
	hostID string
	rows   []Row
	budget time.Duration
	mu     sync.Mutex
}

func (d *deadlineCheckingMessageClient) HostID() string { return d.hostID }

func (d *deadlineCheckingMessageClient) Since(ctx context.Context, _, afterID string, _ int) ([]Row, error) {
	if err := d.record(ctx); err != nil {
		return nil, err
	}
	return fakeRowsAfter(d.rows, afterID), nil
}

func (d *deadlineCheckingMessageClient) Send(ctx context.Context, _, _, _, _ string) error {
	return d.record(ctx)
}

// record stores the remaining budget as it stands, unrounded: the caller
// compares it with a tolerance, which is the honest way to assert on a value
// that has already ticked down by the time the client sees it.
func (d *deadlineCheckingMessageClient) record(ctx context.Context) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("deadlineCheckingMessageClient: call carried no deadline at all")
	}
	remaining := time.Until(deadline)
	d.mu.Lock()
	d.budget = remaining
	d.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("deadlineCheckingMessageClient: %w", err)
	}
	return nil
}

func (d *deadlineCheckingMessageClient) observedBudget() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.budget
}

// blockingMessageClient's Since never returns on its own — it only returns
// once ctx is done, so it can only be unblocked by a caller-side timeout.
type blockingMessageClient struct {
	hostID string
}

func (b *blockingMessageClient) HostID() string { return b.hostID }

func (b *blockingMessageClient) Since(ctx context.Context, _, _ string, _ int) ([]Row, error) {
	<-ctx.Done()
	return nil, fmt.Errorf("blockingMessageClient: %w", ctx.Err())
}

func (b *blockingMessageClient) Send(ctx context.Context, _, _, _, _ string) error {
	<-ctx.Done()
	return fmt.Errorf("blockingMessageClient: %w", ctx.Err())
}

func TestRelay_Broadcast_KnownPanesSingleHost_Delivered(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a"}
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{"host-a": hostA}, map[string]string{
		"pane-a": "host-a", "pane-b": "host-a",
	})

	delivered, err := r.Broadcast(context.Background(), SystemID, []string{"pane-a", "pane-b"}, "hello")
	require.NoError(t, err)
	assert.Equal(t, []string{"pane-a", "pane-b"}, delivered)
	assert.Len(t, hostA.sendCalls, 2)
}

func TestRelay_Broadcast_KnownPanesAcrossTwoHosts_Delivered(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a"}
	hostB := &fakeMessageClient{hostID: "host-b"}
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{"host-a": hostA, "host-b": hostB}, map[string]string{
		"pane-a": "host-a", "pane-b": "host-b",
	})

	delivered, err := r.Broadcast(context.Background(), SystemID, []string{"pane-a", "pane-b"}, "hello")
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"pane-a", "pane-b"}, delivered)
	assert.Len(t, hostA.sendCalls, 1)
	assert.Len(t, hostB.sendCalls, 1)
}

func TestRelay_Broadcast_OneUnknownPane_AllOrNothing(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a"}
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{"host-a": hostA}, map[string]string{
		"pane-a": "host-a",
	})

	delivered, err := r.Broadcast(context.Background(), SystemID, []string{"pane-a", "no-such-pane"}, "hello")
	require.Error(t, err)
	var unknownErr *UnknownPaneError
	require.ErrorAs(t, err, &unknownErr)
	assert.Equal(t, []string{"no-such-pane"}, unknownErr.IDs)
	assert.Nil(t, delivered)
	assert.Empty(t, hostA.sendCalls, "no Send may happen once any pane is unresolved")
}

func TestRelay_Broadcast_SendFailurePartway_ReportsPartialDelivery(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a"}
	hostB := &fakeMessageClient{hostID: "host-b", sendErr: errors.New("ssh: connection lost")}
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{"host-a": hostA, "host-b": hostB}, map[string]string{
		"pane-a": "host-a", "pane-b": "host-b",
	})

	delivered, err := r.Broadcast(context.Background(), SystemID, []string{"pane-a", "pane-b"}, "hello")
	require.Error(t, err)
	assert.Equal(t, []string{"pane-a"}, delivered)
}

func TestRelay_Broadcast_SendFailure_OwnSendLedgerEntryForgotten(t *testing.T) {
	// Regression test: Broadcast records a ledger entry before Send so a
	// fast poll racing a *successful* Send can still match it — but if Send
	// then fails, that entry must not stay live for the rest of its TTL.
	// Otherwise any pane on the destination host could forge a
	// From == SystemID row with the same to/body within that window and
	// have it accepted as legitimate, even though nothing was ever
	// actually delivered.
	hostB := &fakeMessageClient{hostID: "host-b", sendErr: errors.New("ssh: connection lost")}
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{"host-b": hostB}, map[string]string{
		"pane-b": "host-b",
	})

	_, err := r.Broadcast(context.Background(), SystemID, []string{"pane-b"}, "hello")
	require.Error(t, err)

	forged := Row{Host: "host-b", Team: "panemux", From: SystemID, To: "pane-b", Body: "hello"}
	assert.False(t, r.validFrom("host-b", forged),
		"a Send failure must not leave a matchable own-send-ledger entry behind")
}

func TestRelay_Broadcast_SendSucceeds_OwnSendLedgerEntryStillMatchable(t *testing.T) {
	// Contrast case for the regression above: a *successful* Send's ledger
	// entry must remain matchable, since that's the normal path a real
	// relayed-back row is validated against.
	hostB := &fakeMessageClient{hostID: "host-b"}
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{"host-b": hostB}, map[string]string{
		"pane-b": "host-b",
	})

	delivered, err := r.Broadcast(context.Background(), SystemID, []string{"pane-b"}, "hello")
	require.NoError(t, err)
	assert.Equal(t, []string{"pane-b"}, delivered)

	row := Row{Host: "host-b", Team: "panemux", From: SystemID, To: "pane-b", Body: "hello"}
	assert.True(t, r.validFrom("host-b", row), "a successful Send's ledger entry must remain matchable")
}

func TestRelay_Broadcast_DuplicateSuccessfulBroadcast_BothRowsAcceptedOnPollback(t *testing.T) {
	// End-to-end regression test for adversarial review round 2's finding
	// B4a: two successful broadcasts with the identical to/body must each
	// leave the destination host's next poll of that row able to pass
	// from-validation — a duplicate is ordinary input (a user or the
	// command center re-sending the same text), not an attack, and must
	// not silently lose the second occurrence from history.
	hostB := &fakeMessageClient{hostID: "host-b"}
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{"host-b": hostB}, map[string]string{
		"pane-b": "host-b",
	})

	_, err := r.Broadcast(context.Background(), SystemID, []string{"pane-b"}, "hello")
	require.NoError(t, err)
	_, err = r.Broadcast(context.Background(), SystemID, []string{"pane-b"}, "hello")
	require.NoError(t, err)

	row := Row{Host: "host-b", Team: "panemux", From: SystemID, To: "pane-b", Body: "hello"}
	assert.True(t, r.validFrom("host-b", row), "first row must pass from-validation")
	assert.True(t, r.validFrom("host-b", row), "second, independent row must also pass from-validation")
	assert.False(t, r.validFrom("host-b", row), "a third, non-existent row must not pass")
}

func TestRelay_Broadcast_UnreachableHost_Error(t *testing.T) {
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{}, map[string]string{"pane-a": "host-a"})

	delivered, err := r.Broadcast(context.Background(), SystemID, []string{"pane-a"}, "hello")
	require.Error(t, err)
	assert.Empty(t, delivered)
}

func TestRelay_RunLoop_PollsImmediatelyThenOnEachTick(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a"}
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{"host-a": hostA}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	tick := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		r.runLoop(ctx, tick)
		close(done)
	}()

	// Immediate poll on entry.
	require.Eventually(t, func() bool { return hostA.sinceCallCount() == 1 }, time.Second, time.Millisecond)

	tick <- time.Now()
	require.Eventually(t, func() bool { return hostA.sinceCallCount() == 2 }, time.Second, time.Millisecond)

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runLoop did not exit after ctx cancellation")
	}
}

func TestRelay_RunLoop_PollErrorLoggedNotPanicked(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceErr: errors.New("message transport down")}
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{"host-a": hostA}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	tick := make(chan time.Time)
	done := make(chan struct{})

	assert.NotPanics(t, func() {
		go func() {
			r.runLoop(ctx, tick)
			close(done)
		}()
		require.Eventually(t, func() bool { return hostA.sinceCallCount() == 1 }, time.Second, time.Millisecond)
		cancel()
		<-done
	})
}

func TestPollLogsOnlyWhenFailureStateChanges(t *testing.T) {
	logs := captureBoardLog(t)
	client := &fakeMessageClient{hostID: "dev", sinceErr: errors.New("offline")}
	relay := NewRelay(NewBoardCache(), RelayConfig{Clients: map[string]MessageClient{"dev": client}})
	_ = relay.Poll(context.Background())
	_ = relay.Poll(context.Background())
	require.Equal(t, 1, strings.Count(logs.String(), "poll error:"))
	client.sinceErr = nil
	_ = relay.Poll(context.Background())
	client.sinceErr = errors.New("offline")
	_ = relay.Poll(context.Background())
	require.Equal(t, 2, strings.Count(logs.String(), "poll error:"))
}

func TestConcurrentPollTicksLogPersistentHostFailureOnce(t *testing.T) {
	logs := captureBoardLog(t)
	dead := &blockingMessageClient{hostID: "ssh:host-a"}
	healthy := &fakeMessageClient{hostID: "ssh:host-b"}
	relay := NewRelay(NewBoardCache(), RelayConfig{
		Clients:          map[string]MessageClient{dead.HostID(): dead, healthy.HostID(): healthy},
		OperationTimeout: 100 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	tick := make(chan time.Time)
	done := make(chan struct{})
	go func() { relay.runLoop(ctx, tick); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	for round := 0; round < 3; round++ {
		if round > 0 {
			tick <- time.Now()
		}
		require.Eventually(t, func() bool { return healthy.sinceCallCount() >= round*2+1 }, time.Second, time.Millisecond)
		// Another tick polls the healthy host while the dead host is still busy.
		tick <- time.Now()
		require.Eventually(t, func() bool { return healthy.sinceCallCount() >= round*2+2 }, time.Second, time.Millisecond)
		require.Eventually(t, func() bool {
			relay.mu.Lock()
			defer relay.mu.Unlock()
			return !relay.polling[dead.HostID()]
		}, time.Second, time.Millisecond)
	}
	cancel()
	<-done
	require.Equal(t, 1, strings.Count(logs.String(), "poll error:"))
}

// fakeRowsAfter models the port cursor contract for relay tests.
func fakeRowsAfter(rows []Row, after string) []Row {
	if after == "" {
		return rows
	}
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].ID == after {
			return rows[i+1:]
		}
	}
	return rows
}

func TestRelayUsesLiveRoutingForSenderAndDestination(t *testing.T) {
	cache := NewBoardCache()
	client := &fakeMessageClient{hostID: "host-a"}
	panes := map[string]string{}
	relay := NewRelay(cache, RelayConfig{Team: "team", Clients: map[string]MessageClient{"host-a": client},
		CurrentRouting: func() Routing {
			return Routing{PaneHosts: panes, Clients: map[string]MessageClient{"host-a": client}}
		},
	})
	row := Row{Host: "host-a", Team: "team", From: "added", To: SystemID, Body: "hello"}
	relay.processRow(context.Background(), "host-a", row)
	require.Len(t, cache.MessagesSince(0), 1)
	panes = map[string]string{"added": "host-a"}
	relay.processRow(context.Background(), "host-a", row)
	require.Len(t, cache.MessagesSince(0), 2)
	_, err := relay.Broadcast(context.Background(), SystemID, []string{"added"}, "hi")
	require.NoError(t, err)
	panes = map[string]string{"added": "host-b"}
	relay.processRow(context.Background(), "host-a", row)
	require.Len(t, cache.MessagesSince(0), 2, "moving a pane revokes its old host")
	panes = map[string]string{}
	relay.processRow(context.Background(), "host-a", row)
	require.Len(t, cache.MessagesSince(0), 3, "unregistered names are valid again after pane removal")
	_, err = relay.Broadcast(context.Background(), SystemID, []string{"added"}, "hi")
	require.Error(t, err)
}

func TestRelaySkipsAHostRemovedBetweenRoutingSnapshots(t *testing.T) {
	client := &fakeMessageClient{hostID: "removed"}
	first := true
	relay := NewRelay(NewBoardCache(), RelayConfig{CurrentRouting: func() Routing {
		if first {
			first = false
			return Routing{Clients: map[string]MessageClient{"removed": client}}
		}
		return Routing{}
	}})
	require.NoError(t, relay.Poll(context.Background()))
	require.Zero(t, client.sinceCallCount())
	require.Empty(t, relay.Cursors())
}

func TestRelaySkipsTimedOutDestinationForRemainingRows(t *testing.T) {
	source := &fakeMessageClient{hostID: "ssh:host-a"}
	for i := range 5 {
		source.sinceRows = append(source.sinceRows, Row{
			ID: strconv.Itoa(i), Team: "panemux", From: "sender", To: "peer@ssh:host-c",
		})
	}
	source.sinceRows = append(source.sinceRows, Row{ID: "last", Team: "panemux", From: "sender", To: "peer@ssh:host-b"})
	healthy := &fakeMessageClient{hostID: "ssh:host-b"}
	cache := NewBoardCache()
	r := NewRelay(cache, RelayConfig{Team: "panemux", OperationTimeout: 50 * time.Millisecond,
		Clients: map[string]MessageClient{
			"ssh:host-a": source, "ssh:host-b": healthy, "ssh:host-c": &blockingMessageClient{hostID: "ssh:host-c"},
		}})
	started := time.Now()
	_ = r.Poll(context.Background())
	assert.Less(t, time.Since(started), 200*time.Millisecond,
		"one destination must consume at most one timeout per source pass")
	require.Len(t, healthy.sendCalls, 1)
	assert.Len(t, cache.MessagesSince(0), 6, "failed forwarding still records originals and advances the cursor")
	assert.Contains(t, r.Cursors(), CursorEntry{Host: "ssh:host-a", Team: "panemux", Cursor: "last"})
}

func TestRelayRunLoopPollsHealthyHostAgainWhileOtherHostIsBlocked(t *testing.T) {
	healthy := &fakeMessageClient{hostID: "ssh:host-b"}
	r := newTestRelay(NewBoardCache(), map[string]MessageClient{
		"ssh:host-a": &blockingMessageClient{hostID: "ssh:host-a"}, "ssh:host-b": healthy,
	}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	tick := make(chan time.Time, 1)
	done := make(chan struct{})
	go func() { r.runLoop(ctx, tick); close(done) }()
	defer func() { cancel(); <-done }()
	require.Eventually(t, func() bool { return healthy.sinceCallCount() == 1 }, time.Second, time.Millisecond)
	tick <- time.Now()
	require.Eventually(t, func() bool { return healthy.sinceCallCount() == 2 }, time.Second, time.Millisecond)
}
