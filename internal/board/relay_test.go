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
type beforeCall struct {
	beforeID string
	limit    int
}

type fakeMessageClient struct {
	sinceErr    error
	sendErr     error
	hostID      string
	sinceRows   []Row
	readLimits  []int
	sinceAfter  []string
	beforeCalls []beforeCall
	sendCalls   []sentMessage
	mu          sync.Mutex
}

func (f *fakeMessageClient) HostID() string { return f.hostID }

func (f *fakeMessageClient) Since(_ context.Context, _, afterID string, limit int) ([]Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readLimits = append(f.readLimits, limit)
	f.sinceAfter = append(f.sinceAfter, afterID)
	if f.sinceErr != nil {
		return nil, f.sinceErr
	}
	return fakeRowsAfter(f.sinceRows, afterID), nil
}

func (f *fakeMessageClient) MessagesBefore(_ context.Context, _, beforeID string, limit int) ([]Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readLimits = append(f.readLimits, limit)
	f.beforeCalls = append(f.beforeCalls, beforeCall{beforeID: beforeID, limit: limit})
	if f.sinceErr != nil {
		return nil, f.sinceErr
	}
	return fakeRowsBefore(f.sinceRows, beforeID, limit), nil
}

func fakeRowsBefore(rows []Row, beforeID string, limit int) []Row {
	end := len(rows)
	if beforeID != "" {
		anchor := -1
		for i, row := range rows {
			if row.ID == beforeID {
				anchor = i
			}
		}
		if anchor < 0 {
			return nil
		}
		end = anchor
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	return append([]Row(nil), rows[start:end]...)
}

func (f *fakeMessageClient) Send(_ context.Context, team, from, to, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendCalls = append(f.sendCalls, sentMessage{Team: team, From: from, To: to, Body: body})
	return f.sendErr
}

func (f *fakeMessageClient) readCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.readLimits)
}

func newTestRelay(clients map[string]MessageClient, paneHosts map[string]string) *Relay {
	return NewRelay(RelayConfig{
		Team: "panemux", Clients: clients, PaneHosts: paneHosts,
		PollPageSize: 100, BackfillPageSize: 1000,
	})
}

func requireRelayHostIdle(t *testing.T, relay *Relay, host string) {
	t.Helper()
	require.Eventually(t, func() bool {
		relay.mu.Lock()
		defer relay.mu.Unlock()
		return !relay.polling[host]
	}, time.Second, time.Millisecond)
}

func testRelayCursor(r *Relay, host string) string {
	for _, entry := range r.Cursors() {
		if entry.Host == host {
			return entry.Cursor
		}
	}
	return ""
}

func TestRelay_Poll_NoKnownHosts_NoOp(t *testing.T) {
	r := newTestRelay(nil, nil)
	assert.NoError(t, r.Poll(context.Background()))
}

func TestRelay_Poll_AlreadyCanceledContext_ReturnsErrorImmediately(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a"}
	r := newTestRelay(map[string]MessageClient{"host-a": hostA}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := r.Poll(ctx)
	require.Error(t, err)
	assert.Empty(t, hostA.readLimits, "no client call should happen once ctx is already canceled")
}

func TestRelay_Poll_ToKnownPaneDifferentHost_RelaysAndAppendsOnce(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "local", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "claude-a", To: "codex-b", Body: "please review"},
	}}
	hostB := &fakeMessageClient{hostID: "ssh:build"}
	paneHosts := map[string]string{"claude-a": "local", "codex-b": "ssh:build"}
	r := newTestRelay(map[string]MessageClient{"local": hostA, "ssh:build": hostB}, paneHosts)

	require.NoError(t, r.Poll(context.Background()))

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
	paneHosts := map[string]string{"claude-a": "local", "codex-b": "ssh:build"}
	r := newTestRelay(map[string]MessageClient{"local": hostA, "ssh:build": hostB}, paneHosts)

	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, hostB.sendCalls, 1)

	// Simulate message transport on host B actually having stored the relayed row, now
	// visible to a later poll of host B with a host-B-scoped message transport id.
	hostB.sinceRows = append(hostB.sinceRows, Row{
		ID: "1", Team: "panemux", From: hostB.sendCalls[0].From, To: "codex-b", Body: "please review",
	})

	require.NoError(t, r.Poll(context.Background()))

	assert.Len(t, hostB.sendCalls, 1, "host B's own row must never itself be re-relayed (no new Send call)")
}

func TestRelay_Poll_ClientSinceError_LoggedAndDoesNotStopOtherHosts(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceErr: errors.New("message transport down")}
	hostB := &fakeMessageClient{hostID: "host-b", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "pane-b", To: "pane-c", Body: "ok"},
	}}
	hostC := &fakeMessageClient{hostID: "host-c"}
	paneHosts := map[string]string{"pane-b": "host-b", "pane-c": "host-c"}
	r := newTestRelay(map[string]MessageClient{"host-a": hostA, "host-b": hostB, "host-c": hostC}, paneHosts)

	err := r.Poll(context.Background())
	require.Error(t, err)
	require.Len(t, hostC.sendCalls, 1, "host-b must still be processed despite host-a's failure")
	assert.Equal(t, "ok", hostC.sendCalls[0].Body)
}

func TestRelay_Poll_ColdStartUsesBackfillPageSize_SubsequentUseSteadyStatePageSize(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a"}
	r := newTestRelay(map[string]MessageClient{"host-a": hostA}, nil)

	require.NoError(t, r.Poll(context.Background()))
	require.NoError(t, r.Poll(context.Background()))

	require.Len(t, hostA.readLimits, 2)
	assert.Equal(t, 1000, hostA.readLimits[0])
	assert.Equal(t, 100, hostA.readLimits[1])
}

func TestRelay_CursorPersistence_AcrossSimulatedRestart(t *testing.T) {
	source := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "pane-a", To: "pane-b", Body: "one"},
	}}
	dest := &fakeMessageClient{hostID: "host-b"}
	paneHosts := map[string]string{"pane-a": "host-a", "pane-b": "host-b"}
	clients := map[string]MessageClient{"host-a": source, "host-b": dest}
	r1 := newTestRelay(clients, paneHosts)
	require.NoError(t, r1.Poll(context.Background()))
	require.Len(t, dest.sendCalls, 1)

	persisted := r1.Cursors()
	require.Len(t, persisted, 1)
	assert.Equal(t, "1", persisted[0].Cursor)

	// New relay instance ("restart"), seeded from the persisted cursor.
	source.sinceRows = []Row{
		{ID: "1", Team: "panemux", From: "pane-a", To: "pane-b", Body: "one"},
		{ID: "2", Team: "panemux", From: "pane-a", To: "pane-b", Body: "two"},
	}
	r2 := newTestRelay(clients, paneHosts)
	r2.LoadCursors(persisted)
	require.NoError(t, r2.Poll(context.Background()))

	require.Len(t, dest.sendCalls, 2, "only the genuinely new row (id 2) should be delivered after resuming")
	assert.Equal(t, "two", dest.sendCalls[1].Body)
}

func endpointTrackedRelay(source MessageClient, endpoint *string, persist func([]CursorEntry) error) *Relay {
	return NewRelay(RelayConfig{
		Team: "panemux", PollPageSize: 100, BackfillPageSize: 1000,
		CurrentRouting: func() Routing {
			return Routing{
				Clients:   map[string]MessageClient{"ssh:dev": source},
				Endpoints: map[string]string{"ssh:dev": *endpoint},
			}
		},
		PersistCursors: persist,
	})
}

func TestRelayEndpointRoundTripRetainsPerEndpointCursors(t *testing.T) {
	source := &fakeMessageClient{hostID: "ssh:dev", sinceRows: []Row{
		{ID: "a1", Team: "panemux", From: "worker", To: "local-row", Body: "one"},
	}}
	endpoint := "endpoint-a"
	r := endpointTrackedRelay(source, &endpoint, nil)

	require.NoError(t, r.Poll(context.Background()))
	source.sinceRows = []Row{{ID: "b1", Team: "panemux", From: "worker", To: "local-row", Body: "two"}}
	endpoint = "endpoint-b"
	require.NoError(t, r.Poll(context.Background()))
	require.Contains(t, r.Cursors(), CursorEntry{Host: "ssh:dev", Team: "panemux", Cursor: "a1", Endpoint: "endpoint-a"},
		"moving to endpoint B must retain endpoint A's receive position")

	source.sinceRows = []Row{
		{ID: "a1", Team: "panemux", From: "worker", To: "local-row", Body: "one"},
		{ID: "a2", Team: "panemux", From: "worker", To: "local-row", Body: "three"},
	}
	endpoint = "endpoint-a"
	require.NoError(t, r.Poll(context.Background()))

	assert.Equal(t, []int{1000, 1000, 100}, source.readLimits,
		"returning to endpoint A must resume as a warm endpoint rather than paying another cold backfill")
	assert.ElementsMatch(t, []CursorEntry{
		{Host: "ssh:dev", Team: "panemux", Cursor: "a2", Endpoint: "endpoint-a"},
		{Host: "ssh:dev", Team: "panemux", Cursor: "b1", Endpoint: "endpoint-b"},
	}, r.Cursors())
}

func TestRelayEndpointFirstReadUsesBackfillPageSize(t *testing.T) {
	source := &fakeMessageClient{hostID: "ssh:dev"}
	endpoint := "endpoint-a"
	r := endpointTrackedRelay(source, &endpoint, nil)

	require.NoError(t, r.Poll(context.Background()))
	require.NoError(t, r.Poll(context.Background()))
	endpoint = "endpoint-b"
	require.NoError(t, r.Poll(context.Background()))
	require.NoError(t, r.Poll(context.Background()))

	assert.Equal(t, []int{1000, 100, 1000, 100}, source.readLimits,
		"the first successful read from each endpoint is a cold-start backfill, then steady-state polling resumes")
}

func TestRelayUnavailableTransportDoesNotConsumeEndpointBackfill(t *testing.T) {
	source := &fakeMessageClient{hostID: "ssh:dev", sinceErr: ErrMessagesUnavailable}
	endpoint := "endpoint-a"
	r := endpointTrackedRelay(source, &endpoint, nil)

	require.NoError(t, r.Poll(context.Background()), "confirmed transport absence is a skipped source, not relay noise")
	source.sinceErr = nil
	require.NoError(t, r.Poll(context.Background()))
	require.NoError(t, r.Poll(context.Background()))

	assert.Equal(t, []int{1000, 1000, 100}, source.readLimits,
		"an unavailable transport is not a successful empty read and must leave the first read cold")
}

func TestCursorBookSameCursorRewriteIsNotAStateChange(t *testing.T) {
	book := newCursorBook()
	require.True(t, book.set("endpoint-a", "cursor-a"))
	require.False(t, book.set("endpoint-a", "cursor-a"), "rewriting the same cursor is not a state change")
}

func TestRelayEndpointCursorEvictionResetsBackfillState(t *testing.T) {
	source := &fakeMessageClient{hostID: "ssh:dev"}
	endpoint := ""
	r := endpointTrackedRelay(source, &endpoint, nil)

	for i := range 9 {
		endpoint = fmt.Sprintf("endpoint-%d", i)
		require.NoError(t, r.Poll(context.Background()))
		require.NoError(t, r.Poll(context.Background()))
	}
	endpoint = "endpoint-0"
	require.NoError(t, r.Poll(context.Background()))

	want := []int{}
	for range 9 {
		want = append(want, 1000, 100)
	}
	want = append(want, 1000)
	assert.Equal(t, want, source.readLimits,
		"an endpoint whose cursor state was evicted is cold again and must use the backfill page")
}

func TestRelayCursorPersistenceFailureRetriesOnQuietPolls(t *testing.T) {
	source := &fakeMessageClient{
		hostID:    "ssh:dev",
		sinceRows: []Row{{ID: "legacy", Team: "panemux", From: "worker", To: "worker"}},
	}
	endpoint := "endpoint-a"
	persistCalls := 0
	r := endpointTrackedRelay(source, &endpoint, func(entries []CursorEntry) error {
		persistCalls++
		if persistCalls == 1 {
			return errors.New("disk full")
		}
		return nil
	})
	r.LoadCursors([]CursorEntry{{Host: "ssh:dev", Team: "panemux", Cursor: "legacy"}})

	require.ErrorContains(t, r.Poll(context.Background()), "persisting relay cursors")
	require.Equal(t, 1, persistCalls)

	require.NoError(t, r.Poll(context.Background()), "the quiet retry must persist the already adopted legacy cursor")
	require.Equal(t, 2, persistCalls)
	require.NoError(t, r.Poll(context.Background()))
	assert.Equal(t, 2, persistCalls, "once acknowledged, a quiet poll must not keep writing the cursor file")
}

func TestRelayEndpointLegacyCursorMigrationWaitsForIdentityAndPersistsImmediately(t *testing.T) {
	source := &fakeMessageClient{
		hostID:    "ssh:dev",
		sinceRows: []Row{{ID: "legacy", Team: "panemux", From: "worker", To: "worker"}},
	}
	endpoint := ""
	var snapshots [][]CursorEntry
	r := endpointTrackedRelay(source, &endpoint, func(entries []CursorEntry) error {
		snapshots = append(snapshots, entries)
		return nil
	})
	r.LoadCursors([]CursorEntry{{Host: "ssh:dev", Team: "panemux", Cursor: "legacy"}})

	require.NoError(t, r.Poll(context.Background()))
	assert.Zero(t, source.readCallCount(), "an endpointless client must not be polled before its SSH identity is known")
	assert.Empty(t, snapshots, "an unconfirmed endpoint must not adopt the legacy cursor")
	assert.Equal(t, []CursorEntry{{Host: "ssh:dev", Team: "panemux", Cursor: "legacy"}}, r.Cursors())

	endpoint = "endpoint-a"
	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, snapshots, 1, "adoption is durable even when the first confirmed poll finds no rows after the cursor")
	assert.Equal(t,
		[]CursorEntry{{Host: "ssh:dev", Team: "panemux", Cursor: "legacy", Endpoint: "endpoint-a"}},
		snapshots[0])
	require.Equal(t, []int{1000}, source.readLimits,
		"the confirmed endpoint's first read is a backward-paginated cold backfill")

	endpoint = "endpoint-b"
	require.NoError(t, r.Poll(context.Background()))
	assert.Equal(t, []int{1000, 1000}, source.readLimits,
		"a replacement endpoint has its own cold read and must never reinterpret the already migrated legacy cursor")
	assert.Len(t, snapshots, 2, "the replacement endpoint persists its own independently cold cursor")
}

func TestRelayEndpointCursorHistoryIsBoundedFIFO(t *testing.T) {
	source := &fakeMessageClient{hostID: "ssh:dev"}
	endpoint := ""
	r := endpointTrackedRelay(source, &endpoint, nil)
	for i := range 9 {
		endpoint = fmt.Sprintf("endpoint-%d", i)
		source.sinceRows = []Row{{ID: fmt.Sprintf("cursor-%d", i), Team: "panemux", From: "worker", To: "local-row"}}
		require.NoError(t, r.Poll(context.Background()))
	}

	want := make([]CursorEntry, 0, 8)
	for i := 1; i < 9; i++ {
		want = append(want, CursorEntry{
			Host: "ssh:dev", Team: "panemux", Cursor: fmt.Sprintf("cursor-%d", i), Endpoint: fmt.Sprintf("endpoint-%d", i),
		})
	}
	assert.Equal(t, want, r.Cursors(), "retain the eight newest endpoint cursors and evict the oldest first")
}

//efficacy:exempt test-only rename to match the documented guarantee; implementation behavior is unchanged
func TestRelay_CursorPersistence_SuccessfulForwardCanDuplicateBeforePersist(t *testing.T) {
	// Simulates a crash between relaying and persisting the cursor: the
	// same row is seen again on the next Poll and is delivered again, not
	// silently deduplicated — the documented accepted tradeoff.
	source := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "pane-a", To: "pane-b", Body: "one"},
	}}
	dest := &fakeMessageClient{hostID: "host-b"}
	paneHosts := map[string]string{"pane-a": "host-a", "pane-b": "host-b"}
	clients := map[string]MessageClient{"host-a": source, "host-b": dest}
	r := newTestRelay(clients, paneHosts)

	require.NoError(t, r.Poll(context.Background()))
	// Cursor deliberately NOT advanced/reloaded — simulate a crash before
	// persistence by constructing a fresh relay with no cursor loaded.
	r2 := newTestRelay(clients, paneHosts)
	require.NoError(t, r2.Poll(context.Background()))

	assert.Len(t, dest.sendCalls, 2, "a row seen again after a lost cursor is delivered again, not dropped")
}

func TestRelay_Poll_PersistCursorsCalledWithSnapshot(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		{ID: "5", Team: "panemux", From: "pane-a", To: "pane-b", Body: "hi"},
	}}
	var captured []CursorEntry
	r := NewRelay(RelayConfig{
		Team: "panemux", Clients: map[string]MessageClient{"host-a": hostA},
		PaneHosts:    map[string]string{"pane-a": "host-a", "pane-b": "host-a"},
		PollPageSize: 100, BackfillPageSize: 1000,
		PersistCursors: func(entries []CursorEntry) error { captured = entries; return nil },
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
	r := NewRelay(RelayConfig{
		Team: "panemux", Clients: map[string]MessageClient{"host-a": hostA},
		PollPageSize: 100, BackfillPageSize: 1000,
		PersistCursors: func([]CursorEntry) error { persistCalls++; return nil },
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
	r := NewRelay(RelayConfig{
		Team: "panemux", Clients: map[string]MessageClient{"host-a": hostA},
		PaneHosts:    map[string]string{"pane-a": "host-a", "pane-b": "host-a"},
		PollPageSize: 100, BackfillPageSize: 1000,
		PersistCursors: func([]CursorEntry) error { persistCalls++; return nil },
	})

	require.NoError(t, r.Poll(context.Background())) // sees row 5, cursor advances
	require.NoError(t, r.Poll(context.Background())) // fakeRowsAfter("5") -> nothing new

	assert.Equal(t, 1, persistCalls, "cursor write must fire exactly once, only when it actually advanced")
}

func TestRelay_Poll_HostOperationTimeout_DoesNotBlockOtherHosts(t *testing.T) {
	// Regression test: a host whose Since call never returns must not wedge
	// the whole Poll pass — every other host must still get polled within
	// the per-host timeout, not block forever behind the stuck one. Uses a
	// tiny injected OperationTimeout so this test doesn't need to actually
	// wait out the real 10s production default.
	blocked := &blockingMessageClient{hostID: "host-a"}
	hostB := &fakeMessageClient{hostID: "host-b"}
	r := NewRelay(RelayConfig{
		Team:             "panemux",
		Clients:          map[string]MessageClient{"host-a": blocked, "host-b": hostB},
		PollPageSize:     100,
		BackfillPageSize: 1000,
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
	assert.Equal(t, 1, hostB.readCallCount(), "host-b must still be polled despite host-a being stuck")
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
			r := NewRelay(RelayConfig{
				Team:             "panemux",
				Clients:          map[string]MessageClient{"host-a": host},
				PaneHosts:        map[string]string{"pane-a": "host-a", "pane-b": "host-a"},
				PollPageSize:     100,
				BackfillPageSize: 1000,
				OperationTimeout: tt.configured,
			})

			require.NoError(t, r.Poll(context.Background()))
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

func (d *deadlineCheckingMessageClient) MessagesBefore(
	ctx context.Context, _, beforeID string, limit int,
) ([]Row, error) {
	if err := d.record(ctx); err != nil {
		return nil, err
	}
	return fakeRowsBefore(d.rows, beforeID, limit), nil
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

func (b *blockingMessageClient) MessagesBefore(ctx context.Context, _, _ string, _ int) ([]Row, error) {
	<-ctx.Done()
	return nil, fmt.Errorf("blockingMessageClient: %w", ctx.Err())
}

func (b *blockingMessageClient) Send(ctx context.Context, _, _, _, _ string) error {
	<-ctx.Done()
	return fmt.Errorf("blockingMessageClient: %w", ctx.Err())
}

func TestRelay_RunLoop_PollsImmediatelyThenOnEachTick(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a"}
	r := newTestRelay(map[string]MessageClient{"host-a": hostA}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	tick := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		r.runLoop(ctx, tick)
		close(done)
	}()

	// Immediate poll on entry.
	require.Eventually(t, func() bool { return hostA.readCallCount() == 1 }, time.Second, time.Millisecond)
	requireRelayHostIdle(t, r, hostA.HostID())

	tick <- time.Now()
	require.Eventually(t, func() bool { return hostA.readCallCount() == 2 }, time.Second, time.Millisecond)
	requireRelayHostIdle(t, r, hostA.HostID())

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runLoop did not exit after ctx cancellation")
	}
}

func TestRelay_RunLoop_PollErrorDoesNotStopFutureTicks(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceErr: errors.New("message transport down")}
	r := newTestRelay(map[string]MessageClient{"host-a": hostA}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	tick := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		r.runLoop(ctx, tick)
		close(done)
	}()

	require.Eventually(t, func() bool { return hostA.readCallCount() == 1 }, time.Second, time.Millisecond)
	requireRelayHostIdle(t, r, hostA.HostID())
	tick <- time.Now()
	require.Eventually(t, func() bool { return hostA.readCallCount() == 2 }, time.Second, time.Millisecond)
	requireRelayHostIdle(t, r, hostA.HostID())

	hostA.mu.Lock()
	hostA.sinceErr = nil
	hostA.mu.Unlock()
	tick <- time.Now()
	require.Eventually(t, func() bool { return hostA.readCallCount() == 3 }, time.Second, time.Millisecond)

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runLoop did not exit after ctx cancellation")
	}
}

func TestPollLogsOnlyWhenFailureStateChanges(t *testing.T) {
	logs := captureBoardLog(t)
	client := &fakeMessageClient{hostID: "dev", sinceErr: errors.New("offline")}
	relay := NewRelay(RelayConfig{Clients: map[string]MessageClient{"dev": client}})
	_ = relay.Poll(context.Background())
	_ = relay.Poll(context.Background())
	require.Equal(t, 1, strings.Count(logs.String(), "poll error:"))
	client.sinceErr = nil
	_ = relay.Poll(context.Background())
	client.sinceErr = errors.New("offline")
	_ = relay.Poll(context.Background())
	require.Equal(t, 2, strings.Count(logs.String(), "poll error:"))
}

func TestSerializedPollPassesLogPersistentHostFailureOnce(t *testing.T) {
	logs := captureBoardLog(t)
	dead := &blockingMessageClient{hostID: "ssh:host-a"}
	healthy := &fakeMessageClient{hostID: "ssh:host-b"}
	relay := NewRelay(RelayConfig{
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
		require.Eventually(t, func() bool { return healthy.readCallCount() >= round+1 }, time.Second, time.Millisecond)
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
	source := &fakeMessageClient{hostID: "host-a"}
	dest := &fakeMessageClient{hostID: "ssh:host-b"}
	clients := map[string]MessageClient{"host-a": source, "ssh:host-b": dest}
	panes := map[string]string{}
	relay := NewRelay(RelayConfig{Team: "team", Clients: clients,
		CurrentRouting: func() Routing {
			return Routing{PaneHosts: panes, Clients: clients}
		},
	})
	row := Row{Host: "host-a", Team: "team", From: "added", To: "peer@ssh:host-b", Body: "hello"}
	pollRow := func(id string) {
		row.ID = id
		source.sinceRows = append(source.sinceRows, row)
		require.NoError(t, relay.Poll(context.Background()))
	}
	pollRow("1")
	require.Len(t, dest.sendCalls, 1, "an unregistered sender is valid")

	panes = map[string]string{"added": "host-a"}
	pollRow("2")
	require.Len(t, dest.sendCalls, 2, "a sender registered on the source host remains valid")

	panes = map[string]string{"added": "ssh:host-b"}
	pollRow("3")
	require.Len(t, dest.sendCalls, 2, "moving a pane revokes its old host")
	panes = map[string]string{}
	pollRow("4")
	require.Len(t, dest.sendCalls, 3, "unregistered names are valid again after pane removal")
}

func TestRelaySkipsAHostRemovedBetweenRoutingSnapshots(t *testing.T) {
	client := &fakeMessageClient{hostID: "removed"}
	first := true
	relay := NewRelay(RelayConfig{CurrentRouting: func() Routing {
		if first {
			first = false
			return Routing{Clients: map[string]MessageClient{"removed": client}}
		}
		return Routing{}
	}})
	require.NoError(t, relay.Poll(context.Background()))
	require.Zero(t, client.readCallCount())
	require.Empty(t, relay.Cursors())
}

func TestRelayTimedOutDestinationBlocksLaterRowsFromTheSameSender(t *testing.T) {
	source := &fakeMessageClient{hostID: "ssh:host-a"}
	for i := range 5 {
		source.sinceRows = append(source.sinceRows, Row{
			ID: strconv.Itoa(i), Team: "panemux", From: "sender", To: "peer@ssh:host-c",
		})
	}
	source.sinceRows = append(source.sinceRows, Row{ID: "last", Team: "panemux", From: "sender", To: "peer@ssh:host-b"})
	healthy := &fakeMessageClient{hostID: "ssh:host-b"}
	r := NewRelay(RelayConfig{Team: "panemux", OperationTimeout: 50 * time.Millisecond,
		Clients: map[string]MessageClient{
			"ssh:host-a": source, "ssh:host-b": healthy, "ssh:host-c": &blockingMessageClient{hostID: "ssh:host-c"},
		}})
	started := time.Now()
	err := r.Poll(context.Background())
	require.ErrorContains(t, err, "context deadline exceeded")
	assert.Less(t, time.Since(started), 200*time.Millisecond,
		"the blocked row must consume only the bounded destination operation timeout")
	assert.Empty(t, healthy.sendCalls,
		"a later row from the same sender must not overtake the failed row")
	assert.Empty(t, testRelayCursor(r, "ssh:host-a"), "the failed row must not acknowledge a receive position")
}

func TestRelayRunLoopCoalescesTicksWhileAPollIsBusy(t *testing.T) {
	healthy := &fakeMessageClient{hostID: "ssh:host-b"}
	r := NewRelay(RelayConfig{
		Team: "panemux", OperationTimeout: 50 * time.Millisecond,
		Clients: map[string]MessageClient{
			"ssh:host-a": &blockingMessageClient{hostID: "ssh:host-a"}, "ssh:host-b": healthy,
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	tick := make(chan time.Time, 1)
	done := make(chan struct{})
	go func() { r.runLoop(ctx, tick); close(done) }()
	defer func() { cancel(); <-done }()

	require.Eventually(t, func() bool { return healthy.readCallCount() == 1 }, time.Second, time.Millisecond)
	// A time.Ticker channel has capacity one. While the synchronous pass is
	// still busy, a second pending tick is dropped rather than becoming a
	// third overlapping or queued pass.
	tick <- time.Now()
	select {
	case tick <- time.Now():
		t.Fatal("the test tick channel must model time.Ticker's single pending tick")
	default:
	}
	require.Eventually(t, func() bool { return healthy.readCallCount() == 2 }, time.Second, time.Millisecond)
	assert.Never(t, func() bool { return healthy.readCallCount() > 2 }, 150*time.Millisecond, 10*time.Millisecond,
		"ticks that arrive during one busy pass must coalesce into at most one later pass")
}

func TestRelayPersistedEndpointMatchKeepsCursor(t *testing.T) {
	source := &fakeMessageClient{
		hostID:    "ssh:dev",
		sinceRows: []Row{{ID: "legacy", Team: "panemux", From: "worker", To: "worker"}},
	}
	r := NewRelay(RelayConfig{
		Team: "panemux", PollPageSize: 100, BackfillPageSize: 1000,
		CurrentRouting: func() Routing {
			return Routing{
				Clients:   map[string]MessageClient{"ssh:dev": source},
				Endpoints: map[string]string{"ssh:dev": "endpoint-a"},
			}
		},
	})
	r.LoadCursors([]CursorEntry{{Host: "ssh:dev", Team: "panemux", Cursor: "legacy", Endpoint: "endpoint-a"}})

	require.NoError(t, r.Poll(context.Background()))
	require.Equal(t,
		[]CursorEntry{{Host: "ssh:dev", Team: "panemux", Cursor: "legacy", Endpoint: "endpoint-a"}},
		r.Cursors())
	require.Len(t, source.beforeCalls, 1)
	assert.Equal(t, beforeCall{beforeID: "", limit: 1000}, source.beforeCalls[0],
		"the first page is enough when the persisted cursor is present in that page")
}
