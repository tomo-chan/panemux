package board

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type relayManualClock struct {
	now time.Time
	mu  sync.Mutex
}

func newRelayManualClock() *relayManualClock {
	return &relayManualClock{now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (c *relayManualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *relayManualClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type memberListingClient struct {
	membersErr error
	*fakeMessageClient
	members      []string
	memberCalls  int
	membersCalls sync.Mutex
}

func (c *memberListingClient) Members(context.Context, string) ([]string, error) {
	c.membersCalls.Lock()
	c.memberCalls++
	c.membersCalls.Unlock()
	if c.membersErr != nil {
		return nil, c.membersErr
	}
	return append([]string(nil), c.members...), nil
}

func (c *memberListingClient) memberCallCount() int {
	c.membersCalls.Lock()
	defer c.membersCalls.Unlock()
	return c.memberCalls
}

func relayDeliveryRow(id, body string) Row {
	return Row{ID: id, Team: "panemux", From: "worker", To: "orch@ssh:build", Body: body}
}

func newDeliveryRelay(
	clock *relayManualClock, clients map[string]MessageClient, persist func([]CursorEntry) error,
) *Relay {
	return NewRelay(RelayConfig{
		Team: "panemux", Clients: clients, PollPageSize: 2, BackfillPageSize: 2,
		PersistCursors: persist, Now: clock.Now,
	})
}

func TestRelayDeliveryFailedSendDoesNotAdvanceCursorAndRetriesSameRow(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{relayDeliveryRow("1", "first")}}
	dest := &fakeMessageClient{hostID: "ssh:build", sendErr: errors.New("ssh unavailable")}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)

	require.ErrorContains(t, r.Poll(context.Background()), "ssh unavailable")
	assert.Empty(t, testRelayCursor(r, "local"), "a row whose destination write failed must not advance the source cursor")
	require.Len(t, dest.sendCalls, 1)

	dest.sendErr = nil
	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, dest.sendCalls, 2, "the same row must be retried after the destination recovers")
	assert.Equal(t, "first", dest.sendCalls[1].Body)
	assert.Equal(t, "1", testRelayCursor(r, "local"))
}

func TestRelayDeliveryPaginatesBackToCursorWithoutDroppingRows(t *testing.T) {
	clock := newRelayManualClock()
	rows := []Row{
		relayDeliveryRow("1", "one"), relayDeliveryRow("2", "two"), relayDeliveryRow("3", "three"),
		relayDeliveryRow("4", "four"), relayDeliveryRow("5", "five"),
	}
	source := &fakeMessageClient{hostID: "local", sinceRows: rows}
	dest := &fakeMessageClient{hostID: "ssh:build"}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)
	r.LoadCursors([]CursorEntry{{Host: "local", Team: "panemux", Cursor: "2"}})

	require.NoError(t, r.Poll(context.Background()))
	got := make([]string, 0, len(dest.sendCalls))
	for _, call := range dest.sendCalls {
		got = append(got, call.Body)
	}
	assert.Equal(t, []string{"three", "four", "five"}, got,
		"backward pages must recover every row after the cursor instead of dropping rows outside one newest window")
	require.Len(t, source.beforeCalls, 2)
	assert.Equal(t, "", source.beforeCalls[0].beforeID)
	assert.Equal(t, "4", source.beforeCalls[1].beforeID,
		"the next older page must be anchored on the oldest row of the newer page")
}

func TestRelayDeliveryMissingCursorIsPossibleLossAndDoesNotSkipForward(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{relayDeliveryRow("1", "one")}}
	dest := &fakeMessageClient{hostID: "ssh:build"}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)
	r.LoadCursors([]CursorEntry{{Host: "local", Team: "panemux", Cursor: "missing"}})

	err := r.Poll(context.Background())
	require.ErrorContains(t, err, "possible loss")
	assert.Empty(t, dest.sendCalls, "a missing cursor must not be treated as permission to deliver the newest window")
	assert.True(t, r.DeliveryStatus().PossibleLoss)
	reads := len(source.beforeCalls)
	require.ErrorContains(t, r.Poll(context.Background()), "possible loss")
	assert.Len(t, source.beforeCalls, reads, "a source already marked as possible loss must not be read again")
}

func TestRelayDeliveryFailureDoesNotSendLaterRowsFromSameSenderFirst(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{
		relayDeliveryRow("1", "first"), relayDeliveryRow("2", "second"),
	}}
	dest := &fakeMessageClient{hostID: "ssh:build", sendErr: errors.New("down")}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)

	require.Error(t, r.Poll(context.Background()))
	require.Len(t, dest.sendCalls, 1, "a later row from the same sender must not overtake a failed earlier row")
	assert.Equal(t, "first", dest.sendCalls[0].Body)

	dest.sendErr = nil
	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, dest.sendCalls, 3)
	assert.Equal(t, "first", dest.sendCalls[1].Body)
	assert.Equal(t, "second", dest.sendCalls[2].Body)
}

func TestRelayDeliveryPersistsEachDeliveredRowBeforeContinuing(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{
		relayDeliveryRow("1", "first"), relayDeliveryRow("2", "second"),
	}}
	dest := &fakeMessageClient{hostID: "ssh:build"}
	persistCalls := 0
	failPersist := true
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, func([]CursorEntry) error {
		persistCalls++
		if failPersist {
			return errors.New("cursor disk blocked")
		}
		return nil
	})

	require.ErrorContains(t, r.Poll(context.Background()), "cursor disk blocked")
	require.Len(t, dest.sendCalls, 1,
		"the second row must not be sent before the first row's cursor write is acknowledged")

	failPersist = false
	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, dest.sendCalls, 2,
		"the already delivered row must not be sent again once its in-memory cursor is durable")
	assert.Equal(t, "second", dest.sendCalls[1].Body)
	assert.GreaterOrEqual(t, persistCalls, 3, "one retry for row one plus one write for row two")
	assert.Equal(t, "2", testRelayCursor(r, "local"))
}

func TestRelayDeliveryCrashAfterSendBeforePersistDuplicatesOnlyThatRow(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{
		relayDeliveryRow("1", "first"), relayDeliveryRow("2", "second"),
	}}
	dest := &fakeMessageClient{hostID: "ssh:build"}
	clients := map[string]MessageClient{"local": source, "ssh:build": dest}
	first := newDeliveryRelay(clock, clients, func([]CursorEntry) error { return errors.New("disk full") })
	require.Error(t, first.Poll(context.Background()))
	require.Len(t, dest.sendCalls, 1)

	restarted := newDeliveryRelay(clock, clients, func([]CursorEntry) error { return nil })
	require.NoError(t, restarted.Poll(context.Background()))
	bodies := make([]string, 0, len(dest.sendCalls))
	for _, call := range dest.sendCalls {
		bodies = append(bodies, call.Body)
	}
	assert.Equal(t, []string{"first", "first", "second"}, bodies,
		"only the row whose acknowledgment was lost may duplicate; later rows remain single-copy")
}

func TestRelayDeliveryUnknownHostBouncesAndCompletesRow(t *testing.T) {
	clock := newRelayManualClock()
	row := relayDeliveryRow("1", "wrong host")
	row.To = "orch@ssh:missing"
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{row}}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source}, nil)

	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, source.sendCalls, 1)
	notice := source.sendCalls[0]
	assert.Equal(t, SystemID, notice.From)
	assert.Equal(t, "worker", notice.To)
	assert.Contains(t, notice.Body, "was not delivered")
	assert.Contains(t, notice.Body, "unknown host")
	assert.Equal(t, "1", testRelayCursor(r, "local"),
		"an incorrect destination is completed after its non-delivery notice")
}

func TestRelayDeliveryUnknownRecipientBouncesAndCompletesRow(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{relayDeliveryRow("1", "wrong name")}}
	dest := &memberListingClient{
		fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"},
		members:           []string{"someone-else"},
	}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)

	require.NoError(t, r.Poll(context.Background()))
	assert.Empty(t, dest.sendCalls, "an unknown destination name must not be written through --force")
	require.Len(t, source.sendCalls, 1)
	assert.Contains(t, source.sendCalls[0].Body, "unknown recipient")
	assert.Equal(t, "1", testRelayCursor(r, "local"))
}

func TestRelayDeliveryRosterIsReadOnceForABatchToTheSameDestination(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{
		relayDeliveryRow("1", "first"), relayDeliveryRow("2", "second"),
	}}
	dest := &memberListingClient{fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"}, members: []string{"orch"}}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)

	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, dest.sendCalls, 2)
	assert.Equal(t, 1, dest.memberCallCount(),
		"rows already admitted in one source batch must not each cost another destination roster read")
}

func TestRelayDeliveryRosterReadFailureIsUnreachableNotAnUnknownName(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{relayDeliveryRow("1", "wait")}}
	dest := &memberListingClient{
		fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"},
		membersErr:        errors.New("ssh unavailable"),
	}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)

	require.ErrorContains(t, r.Poll(context.Background()), "read destination roster")
	assert.Empty(t, source.sendCalls, "an unreadable roster must not be treated as proof that the recipient is unknown")
	assert.Empty(t, testRelayCursor(r, "local"), "the row remains retryable while the destination cannot answer")

	dest.membersErr = nil
	dest.members = []string{"orch"}
	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, dest.sendCalls, 1)
	assert.Equal(t, "1", testRelayCursor(r, "local"))
}

func TestRelayDeliveryWarnsOnceAfterTenMinutesAndGivesUpAfterADay(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{relayDeliveryRow("1", "stuck")}}
	dest := &fakeMessageClient{hostID: "ssh:build", sendErr: errors.New("unreachable")}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)

	require.Error(t, r.Poll(context.Background()))
	clock.Advance(9 * time.Minute)
	require.Error(t, r.Poll(context.Background()))
	assert.Empty(t, source.sendCalls, "no warning before ten continuous minutes")

	clock.Advance(time.Minute)
	require.Error(t, r.Poll(context.Background()))
	require.Len(t, source.sendCalls, 1)
	assert.Contains(t, source.sendCalls[0].Body, "still undelivered")
	require.Error(t, r.Poll(context.Background()))
	assert.Len(t, source.sendCalls, 1, "the ten-minute warning is sent once")

	clock.Advance(23*time.Hour + 50*time.Minute)
	require.NoError(t, r.Poll(context.Background()), "the row is complete once the final non-delivery notice is written")
	require.Len(t, source.sendCalls, 2)
	assert.Contains(t, source.sendCalls[1].Body, "was not delivered")
	assert.Contains(t, source.sendCalls[1].Body, "giving up")
	assert.Equal(t, "1", testRelayCursor(r, "local"))
}

func TestRelayDeliveryStatusReportsPendingCountOldestAgeAndLoss(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{
		relayDeliveryRow("1", "first"), relayDeliveryRow("2", "second"),
	}}
	dest := &fakeMessageClient{hostID: "ssh:build", sendErr: errors.New("unreachable")}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)

	require.Error(t, r.Poll(context.Background()))
	clock.Advance(5 * time.Minute)
	status := r.DeliveryStatus()
	require.Contains(t, status.ByDestination, "ssh:build")
	assert.Equal(t, 2, status.ByDestination["ssh:build"].Pending)
	assert.Equal(t, 5*time.Minute, status.ByDestination["ssh:build"].OldestPendingFor)
	assert.False(t, status.PossibleLoss)
}

func TestRelayStoppedDestinationDoesNotRereadSource(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{relayDeliveryRow("1", "queued")}}
	dest := &pausingClient{fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"}, paused: true}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)

	require.ErrorContains(t, r.Poll(context.Background()), "updating")
	calls := len(source.beforeCalls)
	require.NotZero(t, calls)
	require.ErrorContains(t, r.Poll(context.Background()), "updating")
	assert.Len(t, source.beforeCalls, calls,
		"a destination that is not accepting rows must not make the relay reread the source")

	dest.paused = false
	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, dest.sendCalls, 1)
}

func TestRelayRunLoopIsSynchronousWhileCursorPersistenceBlocks(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{relayDeliveryRow("1", "queued")}}
	dest := &fakeMessageClient{hostID: "ssh:build"}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, func([]CursorEntry) error {
		once.Do(func() { close(started) })
		<-release
		return nil
	})

	ctx, cancel := context.WithCancel(context.Background())
	tick := make(chan time.Time, 4)
	done := make(chan struct{})
	go func() { r.runLoop(ctx, tick); close(done) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the first poll did not reach cursor persistence")
	}
	for range 3 {
		tick <- clock.Now()
	}
	assert.Len(t, source.beforeCalls, 1,
		"later ticks must not start overlapping polls while one persistence attempt is blocked")

	close(release)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runLoop did not stop after cancellation")
	}
}

func TestRelayDeliveryNoticeIsTerminalAndNeverRelayed(t *testing.T) {
	logs := captureBoardLog(t)
	clock := newRelayManualClock()
	row := relayDeliveryRow("1", "wrong host")
	row.To = "orch@ssh:missing"
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{row}}
	dest := &fakeMessageClient{hostID: "ssh:build"}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)

	require.NoError(t, r.Poll(context.Background()))
	notice := source.sendCalls[0]
	source.sinceRows = append(source.sinceRows, Row{
		ID: "2", Team: notice.Team, From: notice.From, To: notice.To, Body: notice.Body,
	})
	require.NoError(t, r.Poll(context.Background()))
	assert.Empty(t, dest.sendCalls, "a _system non-delivery notice must never be relayed")
	assert.NotContains(t, logs.String(), "dropping invalid row",
		"a panemux-originated notice must match the own-send ledger when it is read back")
	assert.Equal(t, "2", testRelayCursor(r, "local"))
}

func TestRelayDeliveryNotificationBodyStaysPlainAndDoesNotQuoteOriginal(t *testing.T) {
	clock := newRelayManualClock()
	row := relayDeliveryRow("1", "secret original body")
	row.To = "orch@ssh:missing"
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{row}}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source}, nil)

	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, source.sendCalls, 1)
	assert.NotContains(t, source.sendCalls[0].Body, "secret original body")
	assert.True(t, strings.HasPrefix(source.sendCalls[0].Body, "panemux relay:"),
		"the notice shape should be plain text in agmsg's existing style")
}

func TestRelayDeliveryRestartPreservesFailureTimingAndWarningBit(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{relayDeliveryRow("1", "stuck")}}
	dest := &fakeMessageClient{hostID: "ssh:build", sendErr: errors.New("unreachable")}
	clients := map[string]MessageClient{"local": source, "ssh:build": dest}
	var persisted []CursorEntry
	persist := func(entries []CursorEntry) error {
		persisted = append([]CursorEntry(nil), entries...)
		return nil
	}
	first := newDeliveryRelay(clock, clients, persist)

	require.Error(t, first.Poll(context.Background()))
	clock.Advance(deliveryWarningAfter)
	require.Error(t, first.Poll(context.Background()))
	require.Len(t, source.sendCalls, 1, "the first relay writes the one-shot ten-minute warning")
	require.NotEmpty(t, persisted, "failure timing must reach the same durable snapshot as the cursor state")

	clock.Advance(23*time.Hour - deliveryWarningAfter)
	restarted := newDeliveryRelay(clock, clients, persist)
	restarted.LoadCursors(persisted)
	require.Error(t, restarted.Poll(context.Background()))
	assert.Len(t, source.sendCalls, 1, "a restart must not reset and repeat the one-shot warning")

	clock.Advance(59 * time.Minute)
	require.Error(t, restarted.Poll(context.Background()),
		"23:59 after the original failure is still before the 24-hour give-up")
	assert.Len(t, source.sendCalls, 1)

	clock.Advance(time.Minute)
	require.NoError(t, restarted.Poll(context.Background()),
		"completion happens 24h after the original failure, not 24h after restart")
	require.Len(t, source.sendCalls, 2)
	assert.Contains(t, source.sendCalls[1].Body, "giving up")
	assert.Equal(t, "1", testRelayCursor(restarted, "local"))
}

type sendSwapClient struct {
	*memberListingClient
	onSend func()
}

func (c *sendSwapClient) Send(ctx context.Context, team, from, to, body string) error {
	err := c.memberListingClient.Send(ctx, team, from, to, body)
	if c.onSend != nil {
		c.onSend()
	}
	return err
}

func TestRelayDeliveryRosterCacheFollowsConfirmedDestinationEndpoint(t *testing.T) {
	clock := newRelayManualClock()
	firstRow := relayDeliveryRow("1", "first")
	firstRow.To = "first@ssh:build"
	secondRow := relayDeliveryRow("2", "second")
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{firstRow, secondRow}}
	oldDest := &memberListingClient{fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"}, members: []string{"first"}}
	newDest := &memberListingClient{fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"}, members: []string{"orch"}}

	var routingMu sync.Mutex
	clients := map[string]MessageClient{"local": source, "ssh:build": oldDest}
	endpoints := map[string]string{"local": "local-endpoint", "ssh:build": "endpoint-a"}
	paneHosts := map[string]string{}
	snapshotRouting := func() Routing {
		routingMu.Lock()
		defer routingMu.Unlock()
		return Routing{
			Clients:   maps.Clone(clients),
			Endpoints: maps.Clone(endpoints),
			PaneHosts: maps.Clone(paneHosts),
		}
	}
	swapped := false
	oldWithHook := &sendSwapClient{memberListingClient: oldDest, onSend: func() {
		routingMu.Lock()
		defer routingMu.Unlock()
		if swapped {
			return
		}
		swapped = true
		clients["ssh:build"] = newDest
		endpoints["ssh:build"] = "endpoint-b"
	}}
	clients["ssh:build"] = oldWithHook
	r := NewRelay(RelayConfig{
		Team: "panemux", PollPageSize: 2, BackfillPageSize: 2, Now: clock.Now,
		CurrentRouting: snapshotRouting,
	})

	require.NoError(t, r.Poll(context.Background()))
	routingMu.Lock()
	wasSwapped := swapped
	routingMu.Unlock()
	require.True(t, wasSwapped, "the test must replace the confirmed endpoint while the batch drains")
	assert.Equal(t, 1, newDest.memberCallCount(),
		"the replacement endpoint's roster must be read instead of reusing endpoint A's")
	require.Len(t, newDest.sendCalls, 1, "orch exists on the replacement endpoint and must be delivered there")
	assert.Equal(t, "second", newDest.sendCalls[0].Body)
	assert.Empty(t, source.sendCalls, "a deliverable recipient must not receive an unknown-recipient bounce")
}

func TestRelayDeliveryStatusUsesRealSourceHostForQueuedRows(t *testing.T) {
	clock := newRelayManualClock()
	first := relayDeliveryRow("1", "stuck")
	second := relayDeliveryRow("2", "local work")
	second.To = "localjob"
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{first, second}}
	dest := &fakeMessageClient{hostID: "ssh:build", sendErr: errors.New("unreachable")}
	r := NewRelay(RelayConfig{
		Team: "panemux", Clients: map[string]MessageClient{"local": source, "ssh:build": dest},
		PaneHosts: map[string]string{"localjob": "local"}, PollPageSize: 2, BackfillPageSize: 2, Now: clock.Now,
	})

	require.Error(t, r.Poll(context.Background()))
	status := r.DeliveryStatus()
	assert.NotContains(t, status.ByDestination, "local",
		"a queued row already local to its source host is not relay delivery to local")
	assert.Equal(t, 1, status.ByDestination["ssh:build"].Pending)
}

func ExampleDeliveryStatus() {
	status := DeliveryStatus{ByDestination: map[string]DestinationDeliveryStatus{
		"ssh:build": {Pending: 2, OldestPendingFor: 5 * time.Minute},
	}, PossibleLoss: false}
	fmt.Println(
		status.ByDestination["ssh:build"].Pending,
		status.ByDestination["ssh:build"].OldestPendingFor,
		status.PossibleLoss,
	)
	// Output: 2 5m0s false
}

func TestRelayLoadCursorsKeepsMetadataOnlyEndpointCursorEmpty(t *testing.T) {
	failedSince := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r := NewRelay(RelayConfig{Team: "panemux"})
	r.LoadCursors([]CursorEntry{{
		Host: "local", Team: "panemux", Endpoint: "endpoint-a", FailureRowID: "row-1",
		FailedSince: failedSince, WarningSent: true,
	}})

	cursor, hasCursor, changed := r.endpointCursor("local", "endpoint-a")
	assert.False(t, changed)
	assert.False(t, hasCursor, "a metadata-only persisted entry must not become an empty cursor")
	assert.Empty(t, cursor)
	entries := r.Cursors()
	require.Len(t, entries, 1)
	assert.Equal(t, "row-1", entries[0].FailureRowID)
	assert.True(t, entries[0].WarningSent)
}

func TestRelayAdvanceEndpointCursorClearsMatchingFailureMetadata(t *testing.T) {
	failedSince := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r := NewRelay(RelayConfig{Team: "panemux"})
	r.endpointCursor("local", "endpoint-a")
	r.setEndpointFailure("local", "endpoint-a", "row-1", failedSince, true)

	require.True(t, r.advanceEndpointCursor("local", "endpoint-a", "row-1"))
	entries := r.Cursors()
	require.Len(t, entries, 1)
	assert.Equal(t, "row-1", entries[0].Cursor)
	assert.Empty(t, entries[0].FailureRowID, "delivering the failed head row clears its retry metadata")
	assert.True(t, entries[0].FailedSince.IsZero())
	assert.False(t, entries[0].WarningSent)
}

func TestRelaySetEndpointFailureDoesNotRewriteUnchangedMetadata(t *testing.T) {
	failedSince := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r := NewRelay(RelayConfig{Team: "panemux"})
	r.endpointCursor("local", "endpoint-a")
	r.setEndpointFailure("local", "endpoint-a", "row-1", failedSince, true)
	version := r.cursorVersion

	r.setEndpointFailure("local", "endpoint-a", "row-1", failedSince, true)
	assert.Equal(t, version, r.cursorVersion, "unchanged retry metadata must not dirty the cursor snapshot")
}

func TestRelayDeliveryFailureReportsMetadataPersistenceFailure(t *testing.T) {
	persistErr := errors.New("cursor disk full")
	clock := newRelayManualClock()
	r := NewRelay(RelayConfig{
		Team: "panemux", Now: clock.Now,
		PersistCursors: func([]CursorEntry) error { return persistErr },
	})
	r.endpointCursor("local", "endpoint-a")
	pending := pendingDeliveryRow{row: relayDeliveryRow("1", "stuck"), targetHost: "ssh:build"}

	_, completed, err := r.noteDeliveryFailure(
		context.Background(), &fakeMessageClient{hostID: "local"}, "local", "endpoint-a", pending, errors.New("unreachable"),
	)
	require.ErrorIs(t, err, persistErr)
	assert.False(t, completed)
}
