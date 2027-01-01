package relay

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type manualClock struct {
	now    time.Time
	timers []chan time.Time
	mu     sync.Mutex
}

func newManualClock() *manualClock {
	return &manualClock{now: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *manualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *manualClock) After(time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	c.mu.Lock()
	c.timers = append(c.timers, ch)
	c.mu.Unlock()
	return ch
}

func (c *manualClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	timers := append([]chan time.Time(nil), c.timers...)
	c.timers = nil
	c.mu.Unlock()
	for _, ch := range timers {
		ch <- c.Now()
	}
}

func (c *manualClock) timerCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

type fakeDestinationLink struct {
	membersErr  error
	writeErr    error
	writeErrFor func(Write) error
	members     []string
	writes      []Write
	writeCalls  int
	mu          sync.Mutex
}

func (l *fakeDestinationLink) Write(_ context.Context, write Write) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.writeCalls++
	l.writes = append(l.writes, write)
	if l.writeErrFor != nil {
		if err := l.writeErrFor(write); err != nil {
			return err
		}
	}
	if l.writeErr != nil {
		return l.writeErr
	}
	return nil
}

func (l *fakeDestinationLink) Members(context.Context, string) ([]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.membersErr != nil {
		return nil, l.membersErr
	}
	return append([]string(nil), l.members...), nil
}

func (l *fakeDestinationLink) snapshotWrites() []Write {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]Write(nil), l.writes...)
}

func (l *fakeDestinationLink) writesCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.writeCalls
}

func routerRow(to string) HistoryRow {
	return HistoryRow{
		At: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), ID: "row-1", Team: "panemux",
		From: "alice", To: to, Body: "payload",
	}
}

func newTestRouter(t *testing.T, links map[string]DestinationLink, clock Clock) *Router {
	t.Helper()
	router, err := NewRouter(RouterConfig{
		Team: "panemux", Links: func() map[string]DestinationLink { return links },
		Clock: clock, RetryInterval: time.Millisecond, OperationTimeout: time.Second,
	})
	require.NoError(t, err)
	return router
}

func routerTestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	t.Cleanup(cancel)
	return ctx
}

func TestRouterDeliversQualifiedRecipientWithSourceNamespace(t *testing.T) {
	destination := &fakeDestinationLink{members: []string{"bob"}}
	source := &fakeDestinationLink{}
	links := map[string]DestinationLink{"ssh:dev": destination, "local": source}
	router := newTestRouter(t, links, newManualClock())

	outcome, err := router.HandleRow(routerTestContext(t), "local", routerRow("bob@ssh:dev"))
	require.NoError(t, err)
	assert.Equal(t, OutcomeDelivered, outcome)
	writes := destination.snapshotWrites()
	require.Len(t, writes, 1)
	assert.Equal(t, Source{Host: "local", Team: "panemux", RowID: "row-1"}, writes[0].Source)
	assert.Equal(t, "alice@local", writes[0].From)
	assert.Equal(t, "bob", writes[0].To)
	assert.Equal(t, "payload", writes[0].Body)
	assert.Empty(t, source.snapshotWrites(), "successful delivery writes no notice")
}

func TestRouterAcksTerminalRowsWithoutForwarding(t *testing.T) {
	destination := &fakeDestinationLink{members: []string{"bob"}}
	source := &fakeDestinationLink{}
	router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination, "local": source}, newManualClock())
	for _, test := range []struct {
		name string
		row  HistoryRow
	}{
		{name: "unqualified recipient", row: routerRow("bob")},
		{name: "system recipient", row: routerRow("_system@ssh:dev")},
		{name: "wrong team", row: func() HistoryRow { row := routerRow("bob@ssh:dev"); row.Team = "other"; return row }()},
		{
			name: "qualified sender",
			row: func() HistoryRow {
				row := routerRow("bob@ssh:dev")
				row.From = "alice@local"
				return row
			}(),
		},
		{
			name: "system sender",
			row: func() HistoryRow {
				row := routerRow("bob@ssh:dev")
				row.From = "_system"
				return row
			}(),
		},
		{name: "empty row id", row: func() HistoryRow { row := routerRow("bob@ssh:dev"); row.ID = ""; return row }()},
		{name: "invalid body", row: func() HistoryRow { row := routerRow("bob@ssh:dev"); row.Body = ""; return row }()},
		{
			name: "inconsistent oversized marker",
			row: func() HistoryRow {
				row := routerRow("bob@ssh:dev")
				row.BodyOversized = true
				return row
			}(),
		},
		{
			name: "unqualified oversized recipient",
			row: func() HistoryRow {
				row := routerRow("bob")
				row.Body = ""
				row.BodyOversized = true
				return row
			}(),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			outcome, err := router.HandleRow(routerTestContext(t), "local", test.row)
			require.NoError(t, err)
			assert.Equal(t, OutcomeTerminal, outcome)
		})
	}
	assert.Empty(t, destination.snapshotWrites())
	assert.Empty(t, source.snapshotWrites())
}

func TestRouterWritesImmediateNonDeliveryForIncorrectDestinations(t *testing.T) {
	destination := &fakeDestinationLink{members: []string{"known"}}
	source := &fakeDestinationLink{}
	links := map[string]DestinationLink{"ssh:dev": destination, "local": source}
	router := newTestRouter(t, links, newManualClock())
	for _, test := range []struct {
		name string
		to   string
		want string
	}{
		{name: "malformed address", to: "bob@not a host", want: "valid name@host"},
		{name: "unknown host", to: "bob@ssh:unknown", want: "not configured"},
		{name: "recipient absent", to: "absent@ssh:dev", want: "not in the destination host roster"},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := len(source.snapshotWrites())
			outcome, err := router.HandleRow(routerTestContext(t), "local", routerRow(test.to))
			require.NoError(t, err)
			assert.Equal(t, OutcomeNonDelivery, outcome)
			writes := source.snapshotWrites()
			require.Len(t, writes, before+1)
			notice := writes[len(writes)-1]
			assert.Equal(t, "relay-notice", notice.Source.Host)
			assert.Equal(t, "incorrect:row-1", notice.Source.RowID)
			assert.Equal(t, SystemID, notice.From)
			assert.Equal(t, "alice", notice.To)
			assert.Contains(t, notice.Body, test.want)
			assert.NotContains(t, notice.Body, "payload", "notices must not copy message contents")
		})
	}
	assert.Empty(t, destination.snapshotWrites(), "incorrect destinations never reach the destination sink")
}

func TestRouterWritesImmediateNonDeliveryForOversizedRows(t *testing.T) {
	for _, test := range []struct {
		name string
		row  HistoryRow
	}{
		{
			name: "publisher marker",
			row: func() HistoryRow {
				row := routerRow("bob@ssh:dev")
				row.Body = ""
				row.BodyOversized = true
				return row
			}(),
		},
		{
			name: "unmarked oversized body",
			row: func() HistoryRow {
				row := routerRow("bob@ssh:dev")
				row.Body = strings.Repeat("x", MaxBodyBytes+1)
				return row
			}(),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			destination := &fakeDestinationLink{}
			source := &fakeDestinationLink{}
			router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination, "local": source}, newManualClock())

			outcome, err := router.HandleRow(routerTestContext(t), "local", test.row)
			require.NoError(t, err)
			assert.Equal(t, OutcomeNonDelivery, outcome)
			assert.Empty(t, destination.snapshotWrites(), "oversized rows never reach the destination sink")
			writes := source.snapshotWrites()
			require.Len(t, writes, 1)
			assert.Equal(t, "incorrect:row-1", writes[0].Source.RowID)
			assert.Equal(t, SystemID, writes[0].From)
			assert.Equal(t, "alice", writes[0].To)
			assert.Contains(t, writes[0].Body, "message body exceeds the relay 1 MiB limit")
			assert.NotContains(t, writes[0].Body, "payload")
		})
	}
}

func TestRouterDeliversExactlyMaximumBody(t *testing.T) {
	destination := &fakeDestinationLink{members: []string{"bob"}}
	source := &fakeDestinationLink{}
	router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination, "local": source}, newManualClock())
	row := routerRow("bob@ssh:dev")
	row.Body = strings.Repeat("x", MaxBodyBytes)

	outcome, err := router.HandleRow(routerTestContext(t), "local", row)
	require.NoError(t, err)
	assert.Equal(t, OutcomeDelivered, outcome)
	writes := destination.snapshotWrites()
	require.Len(t, writes, 1)
	assert.Len(t, writes[0].Body, MaxBodyBytes)
	assert.Empty(t, source.snapshotWrites())
}

func TestRouterTreatsInvalidExactlyMaximumBodyAsTerminal(t *testing.T) {
	destination := &fakeDestinationLink{members: []string{"bob"}}
	source := &fakeDestinationLink{}
	router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination, "local": source}, newManualClock())
	row := routerRow("bob@ssh:dev")
	row.Body = "\x00" + strings.Repeat("x", MaxBodyBytes-1)

	outcome, err := router.HandleRow(routerTestContext(t), "local", row)
	require.NoError(t, err)
	assert.Equal(t, OutcomeTerminal, outcome)
	assert.Empty(t, destination.snapshotWrites())
	assert.Empty(t, source.snapshotWrites(), "terminal rows are complete without sender-visible notices")
}

func TestRouterOversizedNoticeMustBeWrittenBeforeAck(t *testing.T) {
	destination := &fakeDestinationLink{}
	attempts := 0
	source := &fakeDestinationLink{writeErrFor: func(Write) error {
		attempts++
		if attempts == 1 {
			return errors.New("source down")
		}
		return nil
	}}
	clock := newManualClock()
	router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination, "local": source}, clock)
	row := routerRow("bob@ssh:dev")
	row.Body = ""
	row.BodyOversized = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan string, 1)
	go func() {
		outcome, err := router.HandleRow(ctx, "local", row)
		if err != nil {
			result <- "error: " + err.Error()
			return
		}
		result <- outcome
	}()

	waitForRouterTimer(t, clock)
	select {
	case outcome := <-result:
		t.Fatalf("row was acked before its oversized notice was written: %s", outcome)
	default:
	}
	clock.Advance(time.Millisecond)
	select {
	case outcome := <-result:
		assert.Equal(t, OutcomeNonDelivery, outcome)
	case <-time.After(time.Second):
		t.Fatal("oversized row was not acked after its notice write succeeded")
	}
	assert.Len(t, source.snapshotWrites(), 2, "the first failed notice attempt is retried before ack")
}

func TestRouterTreatsUnavailableDestinationAsImmediateNonDelivery(t *testing.T) {
	destination := &fakeDestinationLink{membersErr: ErrDestinationUnavailable}
	source := &fakeDestinationLink{}
	router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination, "local": source}, newManualClock())

	outcome, err := router.HandleRow(routerTestContext(t), "local", routerRow("bob@ssh:dev"))
	require.NoError(t, err)
	assert.Equal(t, OutcomeNonDelivery, outcome)
	require.Len(t, source.snapshotWrites(), 1)
	assert.Contains(t, source.snapshotWrites()[0].Body, "cannot accept relayed messages")
}

func TestRouterRetriesTransientWriteAndExposesDeliveryStatus(t *testing.T) {
	destination := &fakeDestinationLink{members: []string{"bob"}, writeErr: errors.New("ssh down")}
	source := &fakeDestinationLink{}
	clock := newManualClock()
	router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination, "local": source}, clock)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan string, 1)
	go func() {
		outcome, err := router.HandleRow(ctx, "local", routerRow("bob@ssh:dev"))
		if err != nil {
			result <- "error: " + err.Error()
			return
		}
		result <- outcome
	}()
	require.Eventually(
		t,
		func() bool { return destination.writesCount() == 1 && clock.timerCount() == 1 },
		time.Second,
		time.Millisecond,
	)
	status := router.Status()
	require.Len(t, status.ByDestination, 1)
	assert.Equal(t, 1, status.ByDestination["ssh:dev"].Pending)
	assert.Zero(t, status.ByDestination["ssh:dev"].OldestPendingFor)

	destination.mu.Lock()
	destination.writeErr = nil
	destination.mu.Unlock()
	clock.Advance(time.Millisecond)
	select {
	case outcome := <-result:
		assert.Equal(t, OutcomeDelivered, outcome)
	case <-time.After(time.Second):
		t.Fatal("row did not finish after destination recovered")
	}
	assert.Empty(t, router.Status().ByDestination)
	require.Len(t, destination.snapshotWrites(), 2, "the same row is retried until the sink accepts it")
}

func waitForRouterTimer(t *testing.T, clock *manualClock) {
	t.Helper()
	require.Eventually(t, func() bool { return clock.timerCount() > 0 }, time.Second, time.Millisecond)
}

func TestRouterDoesNotWarnBeforeTenMinutes(t *testing.T) {
	destination := &fakeDestinationLink{members: []string{"bob"}, writeErr: errors.New("ssh down")}
	source := &fakeDestinationLink{}
	clock := newManualClock()
	router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination, "local": source}, clock)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := router.HandleRow(ctx, "local", routerRow("bob@ssh:dev"))
		result <- err
	}()
	require.Eventually(t, func() bool { return destination.writesCount() == 1 }, time.Second, time.Millisecond)
	waitForRouterTimer(t, clock)

	assert.Empty(t, source.snapshotWrites(), "the first retry is before the ten-minute warning boundary")
	cancel()
	require.Error(t, <-result)
}

func TestRouterWritesTenMinuteWarningAndFinalNonDelivery(t *testing.T) {
	destination := &fakeDestinationLink{members: []string{"bob"}, writeErr: errors.New("ssh down")}
	source := &fakeDestinationLink{}
	clock := newManualClock()
	router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination, "local": source}, clock)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan string, 1)
	go func() {
		outcome, err := router.HandleRow(ctx, "local", routerRow("bob@ssh:dev"))
		if err != nil {
			result <- "error: " + err.Error()
			return
		}
		result <- outcome
	}()
	require.Eventually(t, func() bool { return destination.writesCount() == 1 }, time.Second, time.Millisecond)
	waitForRouterTimer(t, clock)

	clock.Advance(10 * time.Minute)
	require.Eventually(t, func() bool {
		for _, write := range source.snapshotWrites() {
			if write.Source.RowID == "warning:row-1" {
				return true
			}
		}
		return false
	}, time.Second, time.Millisecond)
	status := router.Status()
	assert.Equal(t, 1, status.ByDestination["ssh:dev"].Pending)
	assert.Equal(t, 10*time.Minute, status.ByDestination["ssh:dev"].OldestPendingFor)

	waitForRouterTimer(t, clock)
	clock.Advance(23*time.Hour + 50*time.Minute)
	select {
	case outcome := <-result:
		assert.Equal(t, OutcomeNonDelivery, outcome)
	case <-time.After(time.Second):
		t.Fatal("row did not reach final non-delivery")
	}
	var warning, final Write
	for _, write := range source.snapshotWrites() {
		switch write.Source.RowID {
		case "warning:row-1":
			warning = write
		case "final:row-1":
			final = write
		}
	}
	require.NotEmpty(t, warning.Body)
	assert.Contains(t, warning.Body, "after 10 minutes")
	require.NotEmpty(t, final.Body)
	assert.Contains(t, final.Body, "after 24 hours")
	assert.Equal(t, SystemID, final.From)
	assert.Equal(t, "alice", final.To)
	assert.NotContains(t, final.Body, "payload")
}

func TestRouterSuccessfulDeliveryDropsFailedWarningRetry(t *testing.T) {
	destination := &fakeDestinationLink{members: []string{"bob"}, writeErr: errors.New("ssh down")}
	source := &fakeDestinationLink{writeErr: errors.New("source down")}
	clock := newManualClock()
	router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination, "local": source}, clock)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan string, 1)
	go func() {
		outcome, err := router.HandleRow(ctx, "local", routerRow("bob@ssh:dev"))
		if err != nil {
			result <- "error: " + err.Error()
			return
		}
		result <- outcome
	}()
	require.Eventually(t, func() bool { return destination.writesCount() == 1 }, time.Second, time.Millisecond)
	waitForRouterTimer(t, clock)
	clock.Advance(10 * time.Minute)
	require.Eventually(
		t,
		func() bool { return len(source.snapshotWrites()) == 1 && clock.timerCount() > 0 },
		time.Second,
		time.Millisecond,
	)

	destination.mu.Lock()
	destination.writeErr = nil
	destination.mu.Unlock()
	clock.Advance(time.Millisecond)
	select {
	case outcome := <-result:
		assert.Equal(t, OutcomeDelivered, outcome)
	case <-time.After(time.Second):
		t.Fatal("row did not finish after destination recovered")
	}
	assert.Len(t, source.snapshotWrites(), 1, "a warning that could not be written is not retried once delivery succeeds")
}

func TestRouterRowsFromDifferentHostsAreIndependent(t *testing.T) {
	blocked := &fakeDestinationLink{members: []string{"bob"}, writeErr: errors.New("down")}
	open := &fakeDestinationLink{members: []string{"carol"}}
	source := &fakeDestinationLink{}
	links := map[string]DestinationLink{
		"ssh:blocked":  blocked,
		"ssh:open":     open,
		"ssh:source-a": source,
		"ssh:source-b": source,
	}
	clock := newManualClock()
	router := newTestRouter(t, links, clock)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	blockedResult := make(chan error, 1)
	go func() {
		row := routerRow("bob@ssh:blocked")
		row.ID = "blocked-row"
		_, err := router.HandleRow(ctx, "ssh:source-a", row)
		blockedResult <- err
	}()
	require.Eventually(t, func() bool { return blocked.writesCount() == 1 }, time.Second, time.Millisecond)

	row := routerRow("carol@ssh:open")
	row.ID = "open-row"
	outcome, err := router.HandleRow(routerTestContext(t), "ssh:source-b", row)
	require.NoError(t, err)
	assert.Equal(t, OutcomeDelivered, outcome)
	cancel()
	require.Error(t, <-blockedResult)
}

func TestRouterNoticeWriteFailureKeepsRowUnacked(t *testing.T) {
	destination := &fakeDestinationLink{members: []string{}}
	source := &fakeDestinationLink{writeErr: errors.New("source down")}
	clock := newManualClock()
	router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination, "local": source}, clock)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := router.HandleRow(ctx, "local", routerRow("absent@ssh:dev"))
		result <- err
	}()
	waitForRouterTimer(t, clock)
	cancel()
	require.Error(t, <-result)
	assert.Empty(t, router.Status().ByDestination)
}

func TestRouterConstructorValidation(t *testing.T) {
	links := func() map[string]DestinationLink { return nil }
	_, err := NewRouter(RouterConfig{Team: "bad/team", Links: links})
	require.Error(t, err)
	_, err = NewRouter(RouterConfig{Team: "panemux"})
	require.ErrorContains(t, err, "requires destination links")
}

func TestRouterTimingConfigurationBoundaries(t *testing.T) {
	links := func() map[string]DestinationLink { return nil }
	for _, test := range []struct {
		name             string
		retryInterval    time.Duration
		operationTimeout time.Duration
		wantRetry        time.Duration
		wantOperation    time.Duration
	}{
		{
			name: "positive values stay configured", retryInterval: time.Millisecond, operationTimeout: 2 * time.Second,
			wantRetry: time.Millisecond, wantOperation: 2 * time.Second,
		},
		{
			name: "zero values use defaults", wantRetry: defaultRouterRetryInterval,
			wantOperation: defaultRouterOperationTimout,
		},
		{
			name: "negative values use defaults", retryInterval: -time.Millisecond, operationTimeout: -time.Second,
			wantRetry: defaultRouterRetryInterval, wantOperation: defaultRouterOperationTimout,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			router, err := NewRouter(RouterConfig{
				Team: "panemux", Links: links, RetryInterval: test.retryInterval, OperationTimeout: test.operationTimeout,
			})
			require.NoError(t, err)
			assert.Equal(t, test.wantRetry, router.retryInterval)
			assert.Equal(t, test.wantOperation, router.operationTimeout)
		})
	}
}

func TestRouterReturnsMalformedNoticeFailure(t *testing.T) {
	source := &fakeDestinationLink{writeErr: ErrInvalidWrite}
	router := newTestRouter(t, map[string]DestinationLink{"local": source}, newManualClock())
	_, err := router.HandleRow(routerTestContext(t), "local", routerRow("bob@not a host"))
	require.ErrorIs(t, err, ErrInvalidWrite)
}

func TestRouterReturnsOversizedNoticeFailure(t *testing.T) {
	source := &fakeDestinationLink{writeErr: ErrInvalidWrite}
	router := newTestRouter(t, map[string]DestinationLink{"local": source}, newManualClock())
	row := routerRow("bob@ssh:dev")
	row.Body = ""
	row.BodyOversized = true
	_, err := router.HandleRow(routerTestContext(t), "local", row)
	require.ErrorIs(t, err, ErrInvalidWrite)
}

func TestRouterCanceledBeforeDestinationAttempt(t *testing.T) {
	router := newTestRouter(t, map[string]DestinationLink{}, newManualClock())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := router.HandleRow(ctx, "local", routerRow("bob@ssh:dev"))
	require.ErrorIs(t, err, context.Canceled)
}

func TestRouterDestinationAttemptClassifiesRosterAndWriteFailures(t *testing.T) {
	row := routerRow("bob@ssh:dev")
	t.Run("successful write", func(t *testing.T) {
		destination := &fakeDestinationLink{members: []string{"bob"}}
		router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination}, newManualClock())
		delivered, permanent, transient := router.tryDestination(context.Background(), "local", row, "bob", "ssh:dev")
		assert.True(t, delivered)
		assert.Empty(t, permanent)
		assert.NoError(t, transient)
	})
	t.Run("transient roster failure", func(t *testing.T) {
		destination := &fakeDestinationLink{membersErr: errors.New("roster unavailable")}
		router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination}, newManualClock())
		delivered, permanent, transient := router.tryDestination(context.Background(), "local", row, "bob", "ssh:dev")
		assert.False(t, delivered)
		assert.Empty(t, permanent)
		require.ErrorContains(t, transient, "roster unavailable")
	})
	for _, test := range []struct {
		name      string
		err       error
		permanent string
		transient bool
	}{
		{name: "destination unavailable", err: ErrDestinationUnavailable, permanent: "cannot accept relayed messages"},
		{name: "invalid relayed write", err: ErrInvalidWrite, permanent: "rejected as invalid"},
		{name: "ordinary write failure", err: errors.New("write failed"), transient: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			destination := &fakeDestinationLink{members: []string{"bob"}, writeErr: test.err}
			router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination}, newManualClock())
			delivered, permanent, transient := router.tryDestination(context.Background(), "local", row, "bob", "ssh:dev")
			assert.False(t, delivered)
			assert.Contains(t, permanent, test.permanent)
			if test.transient {
				require.ErrorContains(t, transient, "write failed")
			} else {
				assert.NoError(t, transient)
			}
		})
	}
}

func TestRouterWriteNoticeSuccessPaths(t *testing.T) {
	source := &fakeDestinationLink{}
	router := newTestRouter(t, map[string]DestinationLink{"local": source}, newManualClock())
	row := routerRow("bob@ssh:dev")

	require.NoError(t, router.writeNoticeOnce(context.Background(), "local", row, "incorrect", "body"))
	require.NoError(t, router.writeNoticeUntilDone(routerTestContext(t), "local", row, "incorrect", "body"))
	assert.Len(t, source.snapshotWrites(), 2)
}

func TestRouterNoticeSourceLookupFailures(t *testing.T) {
	router := newTestRouter(t, map[string]DestinationLink{}, newManualClock())
	_, err := router.sourceLink("ssh:missing")
	require.ErrorContains(t, err, "not configured")
	err = router.writeNoticeOnce(context.Background(), "ssh:missing", routerRow("bob@ssh:dev"), "incorrect", "body")
	require.ErrorContains(t, err, "not configured")
}

func TestRouterReturnsFailedTerminalNotices(t *testing.T) {
	for _, prefix := range []string{"warning", "final"} {
		t.Run(prefix, func(t *testing.T) {
			destination := &fakeDestinationLink{members: []string{"bob"}, writeErr: errors.New("ssh down")}
			source := &fakeDestinationLink{writeErrFor: func(write Write) error {
				if write.Source.RowID == prefix+":row-1" {
					return ErrInvalidWrite
				}
				return nil
			}}
			clock := newManualClock()
			router := newTestRouter(t, map[string]DestinationLink{"ssh:dev": destination, "local": source}, clock)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan error, 1)
			go func() {
				_, err := router.HandleRow(ctx, "local", routerRow("bob@ssh:dev"))
				result <- err
			}()
			require.Eventually(t, func() bool { return destination.writesCount() == 1 }, time.Second, time.Millisecond)
			waitForRouterTimer(t, clock)
			clock.Advance(10 * time.Minute)
			waitForRouterTimer(t, clock)
			clock.Advance(23*time.Hour + 50*time.Minute)
			require.ErrorIs(t, <-result, ErrInvalidWrite)
		})
	}
}
