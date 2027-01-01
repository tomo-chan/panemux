package relay

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRealClockAnswersNowAndAfter(t *testing.T) {
	before := time.Now()
	now := RealClock.Now()
	after := time.Now()
	assert.False(t, now.Before(before))
	assert.False(t, now.After(after))
	select {
	case fired := <-RealClock.After(0):
		assert.False(t, fired.Before(before))
	case <-time.After(time.Second):
		t.Fatal("real clock did not fire a zero-duration timer")
	}
}

func TestInProcessTransportDeliversRouterOutcome(t *testing.T) {
	router, err := NewRouter(RouterConfig{
		Team: "panemux", Links: func() map[string]DestinationLink { return nil },
	})
	require.NoError(t, err)
	transport := InProcessTransport{Router: router, SourceHost: "local"}
	row := HistoryRow{ID: "row-1", Team: "panemux", From: "alice", To: "bob", Body: "payload"}
	ack, err := transport.Deliver(context.Background(), OutgoingRow{Seq: 7, Row: row})
	require.NoError(t, err)
	assert.Equal(t, Ack{Seq: 7, RowID: "row-1", Outcome: OutcomeTerminal}, ack)
}

func TestInProcessTransportPropagatesRouterFailure(t *testing.T) {
	router, err := NewRouter(RouterConfig{
		Team: "panemux", Links: func() map[string]DestinationLink { return nil },
	})
	require.NoError(t, err)
	transport := InProcessTransport{Router: router, SourceHost: "local"}
	row := HistoryRow{ID: "row-1", Team: "panemux", From: "alice", To: "bob@ssh:dev", Body: "payload"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = transport.Deliver(ctx, OutgoingRow{Seq: 7, Row: row})
	require.ErrorIs(t, err, context.Canceled)
}
