package board

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type writingMessageClient struct {
	writeErr error
	*fakeMessageClient
	writes []MessageWrite
	mu     sync.Mutex
}

func (c *writingMessageClient) WriteMessage(_ context.Context, write MessageWrite) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes = append(c.writes, write)
	return c.writeErr
}

func (c *writingMessageClient) written() []MessageWrite {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]MessageWrite(nil), c.writes...)
}

func newIdentifiedWriteRelay(source, dest MessageClient) *Relay {
	routing := Routing{
		Clients: map[string]MessageClient{"local": source, "ssh:build": dest},
		Endpoints: map[string]string{
			"local":     "local",
			"ssh:build": "sshkey:demo@destination",
		},
	}
	return NewRelay(RelayConfig{
		Team: "panemux", CurrentRouting: func() Routing { return routing },
		PollPageSize: 10, BackfillPageSize: 10,
	})
}

func TestRelayUsesIdentifiedWriteForCrossHostDelivery(t *testing.T) {
	source := &writingMessageClient{fakeMessageClient: &fakeMessageClient{
		hostID: "local", sinceRows: []Row{relayDeliveryRow("row-1", "first")},
	}}
	dest := &writingMessageClient{fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"}}
	relay := newIdentifiedWriteRelay(source, dest)

	require.NoError(t, relay.Poll(context.Background()))
	writes := dest.written()
	require.Len(t, writes, 1)
	assert.Equal(t, MessageWriteID{SourceEndpoint: "local", Team: "panemux", RowID: "row-1"}, writes[0].ID)
	assert.Equal(t, "panemux", writes[0].Team)
	assert.Equal(t, "worker@local", writes[0].From)
	assert.Equal(t, "orch", writes[0].To)
	assert.Equal(t, "first", writes[0].Body)
	assert.Empty(t, dest.sendCalls, "an identified writer must replace the legacy direct send path")
}

func TestRelayMissingDestinationWriterCompletesWithIdentifiedNotice(t *testing.T) {
	source := &writingMessageClient{fakeMessageClient: &fakeMessageClient{
		hostID: "local", sinceRows: []Row{relayDeliveryRow("row-1", "first")},
	}}
	dest := &writingMessageClient{
		writeErr:          ErrMessageWriterMissing,
		fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"},
	}
	relay := newIdentifiedWriteRelay(source, dest)

	require.NoError(t, relay.Poll(context.Background()))
	require.Len(t, dest.written(), 1)
	notices := source.written()
	require.Len(t, notices, 1)
	assert.Equal(t, MessageWriteID{
		SourceEndpoint: "relay-notice:local", Team: "panemux", RowID: "incorrect:row-1",
	}, notices[0].ID)
	assert.Equal(t, SystemID, notices[0].From)
	assert.Equal(t, "worker", notices[0].To)
	assert.Contains(t, notices[0].Body, "was not delivered")
	assert.Contains(t, notices[0].Body, "panemux-agent")
	assert.Equal(t, "row-1", testRelayCursor(relay, "local"),
		"a missing destination agent is a completed incorrect destination")
}

func TestRelayUnreachableDestinationWriterRetriesWithoutNotice(t *testing.T) {
	source := &writingMessageClient{fakeMessageClient: &fakeMessageClient{
		hostID: "local", sinceRows: []Row{relayDeliveryRow("row-1", "first")},
	}}
	dest := &writingMessageClient{
		writeErr:          errors.New("agent dial failed"),
		fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"},
	}
	relay := newIdentifiedWriteRelay(source, dest)

	require.ErrorContains(t, relay.Poll(context.Background()), "agent dial failed")
	assert.Empty(t, source.written(), "an unreachable agent is retried; it is not an immediate incorrect destination")
	assert.Empty(t, testRelayCursor(relay, "local"))
}

func TestRelayRetryNoticesUseDistinctDeterminedWriteIDs(t *testing.T) {
	source := &writingMessageClient{fakeMessageClient: &fakeMessageClient{
		hostID: "local", sinceRows: []Row{relayDeliveryRow("row-1", "first")},
	}}
	dest := &writingMessageClient{
		writeErr:          errors.New("agent unreachable"),
		fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"},
	}
	relay := newIdentifiedWriteRelay(source, dest)
	clock := newRelayManualClock()
	relay.now = clock.Now

	require.Error(t, relay.Poll(context.Background()))
	clock.Advance(deliveryWarningAfter)
	require.Error(t, relay.Poll(context.Background()))
	clock.Advance(deliveryGiveUpAfter - deliveryWarningAfter)
	require.NoError(t, relay.Poll(context.Background()))

	notices := source.written()
	require.Len(t, notices, 2)
	assert.Equal(t, "warning:row-1", notices[0].ID.RowID)
	assert.Equal(t, "final:row-1", notices[1].ID.RowID)
	assert.Equal(t, "relay-notice:local", notices[0].ID.SourceEndpoint)
	assert.Equal(t, notices[0].ID.SourceEndpoint, notices[1].ID.SourceEndpoint)
}
