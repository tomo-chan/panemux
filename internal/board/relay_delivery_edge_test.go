package board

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

type pagingMessageClient struct {
	pageFailures map[string]error
	hostID       string
	rows         []Row
	ignoreBefore bool
}

func (c *pagingMessageClient) HostID() string { return c.hostID }

func (c *pagingMessageClient) Since(_ context.Context, _, afterID string, _ int) ([]Row, error) {
	return fakeRowsAfter(c.rows, afterID), nil
}

func (c *pagingMessageClient) MessagesBefore(_ context.Context, _, beforeID string, limit int) ([]Row, error) {
	if err := c.pageFailures[beforeID]; err != nil {
		return nil, err
	}
	if c.ignoreBefore {
		return fakeRowsBefore(c.rows, "", limit), nil
	}
	return fakeRowsBefore(c.rows, beforeID, limit), nil
}

func (c *pagingMessageClient) Send(context.Context, string, string, string, string) error { return nil }

func pageRows(ids ...string) []Row {
	rows := make([]Row, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, Row{ID: id, Team: "panemux", From: "worker", To: "peer@ssh:build"})
	}
	return rows
}

func rowIDs(rows []Row) []string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func TestRelayPaginationColdStartReadsEntireBacklog(t *testing.T) {
	client := &pagingMessageClient{hostID: "local", rows: pageRows("1", "2", "3", "4", "5")}
	r := newTestRelay(nil, nil)

	rows, err := r.rowsAfterCursor(context.Background(), client, "", 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2", "3", "4", "5"}, rowIDs(rows),
		"a cold cursor must walk short older pages to the beginning rather than stopping at one page")
}

func TestRelayPaginationFailureModesStayExplicit(t *testing.T) {
	r := newTestRelay(nil, nil)
	client := &pagingMessageClient{hostID: "local", rows: pageRows("1", "2")}

	_, err := r.rowsAfterCursor(context.Background(), client, "", 0)
	require.ErrorContains(t, err, "page size")

	empty := &pagingMessageClient{hostID: "local"}
	_, err = r.rowsAfterCursor(context.Background(), empty, "missing", 2)
	require.ErrorIs(t, err, errRelayPossibleLoss)

	olderFailure := &pagingMessageClient{
		hostID: "local", rows: pageRows("1", "2"),
		pageFailures: map[string]error{"1": errors.New("older read failed")},
	}
	_, err = r.rowsAfterCursor(context.Background(), olderFailure, "", 2)
	require.ErrorContains(t, err, "older read failed")

	cursorOlderFailure := &pagingMessageClient{
		hostID: "local", rows: pageRows("1", "2", "3"),
		pageFailures: map[string]error{"2": errors.New("cursor search failed")},
	}
	_, err = r.rowsAfterCursor(context.Background(), cursorOlderFailure, "missing", 2)
	require.ErrorContains(t, err, "cursor search failed")

	exhausted := &pagingMessageClient{hostID: "local", rows: pageRows("1", "2")}
	_, err = r.rowsAfterCursor(context.Background(), exhausted, "missing", 2)
	require.ErrorIs(t, err, errRelayPossibleLoss)

	_, err = r.olderPageWithSize(context.Background(), exhausted, []Row{{ID: ""}}, 2)
	require.ErrorContains(t, err, "empty id")

	_, err = r.olderPageWithSize(context.Background(), olderFailure, []Row{{ID: "1"}}, 2)
	require.ErrorContains(t, err, "older read failed")

	ignoring := &pagingMessageClient{hostID: "local", rows: pageRows("1", "2"), ignoreBefore: true}
	_, err = r.rowsAfterCursor(context.Background(), ignoring, "", 2)
	require.ErrorContains(t, err, "no backward progress")
}

func TestRelayPollRetriesDirtyCursorWriteBeforeReadingAgain(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{relayDeliveryRow("1", "queued")}}
	dest := &fakeMessageClient{hostID: "ssh:build"}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest},
		func([]CursorEntry) error { return errors.New("cursor disk blocked") })

	require.ErrorContains(t, r.Poll(context.Background()), "cursor disk blocked")
	reads := len(source.beforeCalls)
	sends := len(dest.sendCalls)
	require.ErrorContains(t, r.Poll(context.Background()), "persisting relay cursors before new delivery")
	assert.Len(t, source.beforeCalls, reads, "an unacknowledged cursor write must block another source read")
	assert.Len(t, dest.sendCalls, sends, "an unacknowledged cursor write must block another destination write")
}

func TestRelayDirtyCursorWriteFailureIsLoggedOnceBeforeAnotherPass(t *testing.T) {
	logs := captureBoardLog(t)
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{relayDeliveryRow("1", "queued")}}
	dest := &fakeMessageClient{hostID: "ssh:build"}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest},
		func([]CursorEntry) error { return errors.New("cursor disk blocked") })

	require.Error(t, r.Poll(context.Background()))
	before := strings.Count(logs.String(), "persisting relay cursors before new delivery")
	require.ErrorContains(t, r.Poll(context.Background()), "persisting relay cursors before new delivery")
	require.ErrorContains(t, r.Poll(context.Background()), "persisting relay cursors before new delivery")
	assert.Equal(t, before+1, strings.Count(logs.String(), "persisting relay cursors before new delivery"),
		"the global cursor-write retry must stay visible in Run without logging the same failure every tick")
}

type blockingMessagesClient struct {
	started chan struct{}
	release chan struct{}
	hostID  string
	calls   int
	once    sync.Once
	mu      sync.Mutex
}

func (c *blockingMessagesClient) HostID() string { return c.hostID }

func (c *blockingMessagesClient) Since(context.Context, string, string, int) ([]Row, error) {
	return nil, nil
}

func (c *blockingMessagesClient) MessagesBefore(context.Context, string, string, int) ([]Row, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	c.once.Do(func() { close(c.started) })
	<-c.release
	return nil, nil
}

func (c *blockingMessagesClient) Send(context.Context, string, string, string, string) error {
	return nil
}

func (c *blockingMessagesClient) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func TestRelayConcurrentPollSkipsAHostAlreadyPolling(t *testing.T) {
	client := &blockingMessagesClient{hostID: "local", started: make(chan struct{}), release: make(chan struct{})}
	r := newTestRelay(map[string]MessageClient{"local": client}, nil)

	first := make(chan error, 1)
	go func() { first <- r.Poll(context.Background()) }()
	select {
	case <-client.started:
	case <-time.After(time.Second):
		t.Fatal("first poll did not reach the blocking client")
	}

	second := make(chan error, 1)
	go func() { second <- r.Poll(context.Background()) }()
	select {
	case err := <-second:
		require.NoError(t, err)
	case <-time.After(200 * time.Millisecond):
		t.Fatal("a concurrent poll waited behind the host already being polled")
	}
	assert.Equal(t, 1, client.callCount(), "the overlapping poll must not issue a second read")

	close(client.release)
	require.NoError(t, <-first)
}

func TestRelayUnconfirmedDestinationEndpointIsRetriable(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{relayDeliveryRow("1", "queued")}}
	dest := &fakeMessageClient{hostID: "ssh:build"}
	clients := map[string]MessageClient{"local": source, "ssh:build": dest}
	routing := Routing{Clients: clients, Endpoints: map[string]string{"local": "local-endpoint"}}
	r := NewRelay(RelayConfig{
		Team: "panemux", CurrentRouting: func() Routing { return routing },
		Now: clock.Now, PollPageSize: 2, BackfillPageSize: 2,
	})

	err := r.Poll(context.Background())
	require.ErrorContains(t, err, "no confirmed endpoint")
	assert.Empty(t, dest.sendCalls)
	assert.Empty(t, testRelayCursor(r, "local"), "an unconfirmed destination endpoint is not an incorrect recipient")
}

func TestRelayUnsupportedMessageCompletesWithoutAlteringOrRetrying(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{relayDeliveryRow("1", "nul-like")}}
	dest := &fakeMessageClient{hostID: "ssh:build", sendErr: ErrUnsupportedMessage}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)

	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, dest.sendCalls, 1)
	assert.Equal(t, "1", testRelayCursor(r, "local"))
	require.NoError(t, r.Poll(context.Background()))
	assert.Len(t, dest.sendCalls, 1, "a permanently unsupported body must not block the source by retrying forever")
}

func TestRelayUnknownHostNoticeFailureLeavesRowIncomplete(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{
		hostID:    "local",
		sinceRows: []Row{{ID: "1", Team: "panemux", From: "worker", To: "ghost@ssh:missing", Body: "hello"}},
		sendErr:   errors.New("source write failed"),
	}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source}, nil)

	require.ErrorContains(t, r.Poll(context.Background()), "write non-delivery notice")
	assert.Empty(t, testRelayCursor(r, "local"), "an incorrect row is complete only after its notice reaches the source")
	assert.Equal(t, 1, r.DeliveryStatus().ByDestination["ssh:missing"].Pending,
		"the row remains visible while its non-delivery notice is itself undelivered")

	source.sendErr = nil
	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, source.sendCalls, 2, "the failed notice write is retried before the row completes")
	assert.Equal(t, "1", testRelayCursor(r, "local"))
}

func TestRelayFinalNoticeFailureLeavesRowIncomplete(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{
		hostID:    "local",
		sinceRows: []Row{relayDeliveryRow("1", "queued")},
		sendErr:   errors.New("notice write failed"),
	}
	dest := &fakeMessageClient{hostID: "ssh:build", sendErr: errors.New("down")}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)

	require.Error(t, r.Poll(context.Background()), "the first attempt starts the destination failure clock")
	clock.Advance(24 * time.Hour)
	require.ErrorContains(t, r.Poll(context.Background()), "write final non-delivery notice")
	assert.Empty(t, testRelayCursor(r, "local"))

	source.sendErr = nil
	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, source.sendCalls, 2, "the final notice write is retried once the source accepts writes")
	assert.Equal(t, "1", testRelayCursor(r, "local"))
}

func TestRelayFailedWarningWriteDoesNotCountAsSent(t *testing.T) {
	clock := newRelayManualClock()
	source := &fakeMessageClient{
		hostID:    "local",
		sinceRows: []Row{relayDeliveryRow("1", "queued")},
		sendErr:   errors.New("warning write failed"),
	}
	dest := &fakeMessageClient{hostID: "ssh:build", sendErr: errors.New("down")}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)

	require.Error(t, r.Poll(context.Background()), "the first attempt starts the destination failure clock")
	clock.Advance(10 * time.Minute)
	require.Error(t, r.Poll(context.Background()))
	require.Len(t, source.sendCalls, 1, "the failed warning write was attempted")

	source.sendErr = nil
	require.Error(t, r.Poll(context.Background()), "the destination remains unreachable")
	require.Len(t, source.sendCalls, 2, "the warning is retried because the first write did not succeed")
	assert.Contains(t, source.sendCalls[1].Body, "still undelivered")
}

type leaseFailingMessageClient struct {
	MessageClient
	err error
}

func (c *leaseFailingMessageClient) LeaseMessages() (MessageClient, func(), error) {
	return nil, func() {}, c.err
}

type nonReentrantMemberClient struct {
	*fakeMessageClient
	members []string
	leased  bool
	leases  int
}

func (c *nonReentrantMemberClient) LeaseMessages() (MessageClient, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.leased {
		return nil, nil, errors.New("nested admission")
	}
	c.leased = true
	c.leases++
	return c, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.leased = false
	}, nil
}

func (c *nonReentrantMemberClient) Members(context.Context, string) ([]string, error) {
	return append([]string(nil), c.members...), nil
}

func TestRelaySameHostIncorrectRecipientNoticeDoesNotNestedLease(t *testing.T) {
	clock := newRelayManualClock()
	row := relayDeliveryRow("1", "wrong same-host name")
	row.To = "ghost@local"
	source := &nonReentrantMemberClient{
		fakeMessageClient: &fakeMessageClient{hostID: "local", sinceRows: []Row{row}},
		members:           []string{"someone-else"},
	}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source}, nil)

	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, source.sendCalls, 1,
		"writing the source notice must not nest inside the still-held destination lease")
	assert.Equal(t, SystemID, source.sendCalls[0].From)
	assert.Equal(t, "1", testRelayCursor(r, "local"))
}

func TestRelayDeliveryNoticeReportsLeaseFailure(t *testing.T) {
	leaseErr := errors.New("source is updating")
	source := &leaseFailingMessageClient{MessageClient: &fakeMessageClient{hostID: "local"}, err: leaseErr}
	r := newTestRelay(nil, nil)

	err := r.sendDeliveryNotice(
		context.Background(), source, "local",
		Row{ID: "row-1", Team: "panemux", From: "worker"}, deliveryNoticeIncorrect, "notice",
	)
	require.ErrorIs(t, err, leaseErr)
}

func TestRelayDeliveryNoticeSendFailureForgetsLedgerEntry(t *testing.T) {
	sendErr := errors.New("source write failed")
	source := &fakeMessageClient{hostID: "local", sendErr: sendErr}
	r := newTestRelay(nil, nil)

	err := r.sendDeliveryNotice(
		context.Background(), source, "local",
		Row{ID: "row-1", Team: "panemux", From: "worker"}, deliveryNoticeIncorrect, "notice",
	)
	require.ErrorIs(t, err, sendErr)
	assert.False(t, r.ledger.Consume("local", "local", "panemux", "worker", "notice"),
		"a notice write that failed must not leave a forgeable _system ledger entry behind")
}

func TestRelayRunReturnsWhenContextIsCanceled(t *testing.T) {
	r := newTestRelay(nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		r.Run(ctx, time.Hour)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not return after context cancellation")
	}
}

func TestRelayDeliveryStatusSkipsPendingRowWithoutAResolvableDestination(t *testing.T) {
	clock := newRelayManualClock()
	r := newDeliveryRelay(clock, nil, nil)
	r.mu.Lock()
	r.sources["local"] = map[string]*sourceDeliveryState{"": {pending: []pendingDeliveryRow{{
		row:         Row{ID: "corrupt", Team: "panemux", From: "worker", To: "not a valid address"},
		firstSeenAt: clock.Now(),
	}}}}
	r.mu.Unlock()

	status := r.DeliveryStatus()
	assert.Empty(t, status.ByDestination)
	assert.False(t, status.PossibleLoss)
}

func ExampleRelay_DeliveryStatus() {
	clock := newRelayManualClock()
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{relayDeliveryRow("1", "queued")}}
	dest := &fakeMessageClient{hostID: "ssh:build", sendErr: errors.New("down")}
	r := newDeliveryRelay(clock, map[string]MessageClient{"local": source, "ssh:build": dest}, nil)
	_ = r.Poll(context.Background())
	clock.Advance(5 * time.Minute)

	status := r.DeliveryStatus()
	fmt.Println(
		status.ByDestination["ssh:build"].Pending,
		status.ByDestination["ssh:build"].OldestPendingFor,
		status.PossibleLoss,
	)

	// Output: 1 5m0s false
}
