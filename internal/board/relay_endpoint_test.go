package board

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func endpointTestRouting(sourceA, sourceB, dest MessageClient, endpoint *string, useB *bool) func() Routing {
	return func() Routing {
		source := sourceA
		if *useB {
			source = sourceB
		}
		return Routing{
			Clients:   map[string]MessageClient{"local": source, "ssh:build": dest},
			Endpoints: map[string]string{"local": *endpoint, "ssh:build": "destination-endpoint"},
		}
	}
}

func TestRelaySourcePendingStateIsIndependentPerEndpoint(t *testing.T) {
	sourceA := &fakeMessageClient{hostID: "local", sinceRows: []Row{
		{ID: "row-a", Team: "panemux", From: "worker", To: "orch@ssh:build", Body: "from-a"},
	}}
	sourceB := &fakeMessageClient{hostID: "local", sinceRows: []Row{
		{ID: "row-b", Team: "panemux", From: "worker", To: "orch@ssh:build", Body: "from-b"},
	}}
	dest := &fakeMessageClient{hostID: "ssh:build", sendErr: errors.New("destination down")}
	endpoint := "endpoint-a"
	useB := false
	routing := endpointTestRouting(sourceA, sourceB, dest, &endpoint, &useB)
	relay := NewRelay(RelayConfig{
		Team: "panemux", CurrentRouting: routing, PollPageSize: 10, BackfillPageSize: 10,
	})

	require.ErrorContains(t, relay.Poll(context.Background()), "destination down")
	readsA := sourceA.readCallCount()
	endpoint = "endpoint-b"
	useB = true
	require.ErrorContains(t, relay.Poll(context.Background()), "destination down")
	endpoint = "endpoint-a"
	useB = false
	require.ErrorContains(t, relay.Poll(context.Background()), "destination down")

	assert.Equal(t, readsA, sourceA.readCallCount(),
		"returning to endpoint A must retry its retained pending row instead of reading the source again")
}

func TestRelayPossibleLossStateIsIndependentPerEndpoint(t *testing.T) {
	sourceA := &fakeMessageClient{hostID: "local"}
	sourceB := &fakeMessageClient{hostID: "local"}
	dest := &fakeMessageClient{hostID: "ssh:build"}
	endpoint := "endpoint-a"
	useB := false
	routing := endpointTestRouting(sourceA, sourceB, dest, &endpoint, &useB)
	relay := NewRelay(RelayConfig{
		Team: "panemux", CurrentRouting: routing, PollPageSize: 10, BackfillPageSize: 10,
	})
	relay.LoadCursors([]CursorEntry{{Host: "local", Team: "panemux", Endpoint: "endpoint-a", Cursor: "missing"}})

	require.ErrorIs(t, relay.Poll(context.Background()), errRelayPossibleLoss)
	readsA := sourceA.readCallCount()
	endpoint = "endpoint-b"
	useB = true
	require.NoError(t, relay.Poll(context.Background()))
	endpoint = "endpoint-a"
	useB = false
	require.ErrorIs(t, relay.Poll(context.Background()), errRelayPossibleLoss)

	assert.Equal(t, readsA, sourceA.readCallCount(),
		"endpoint A's possible-loss decision must survive a temporary switch to endpoint B")
}

func TestRelayPollErrorDeduplicationIsEndpointScoped(t *testing.T) {
	failure := errors.New("same read failure")
	sourceA := &fakeMessageClient{hostID: "local", sinceErr: failure}
	sourceB := &fakeMessageClient{hostID: "local", sinceErr: failure}
	dest := &fakeMessageClient{hostID: "ssh:build"}
	endpoint := "endpoint-a"
	useB := false
	routing := endpointTestRouting(sourceA, sourceB, dest, &endpoint, &useB)
	relay := NewRelay(RelayConfig{
		Team: "panemux", CurrentRouting: routing, PollPageSize: 10, BackfillPageSize: 10,
	})
	var logs strings.Builder
	oldWriter := log.Writer()
	oldFlags := log.Flags()
	log.SetOutput(&logs)
	log.SetFlags(0)
	defer func() { log.SetOutput(oldWriter); log.SetFlags(oldFlags) }()

	require.Error(t, relay.Poll(context.Background()))
	endpoint = "endpoint-b"
	useB = true
	require.Error(t, relay.Poll(context.Background()))

	assert.Equal(t, 2, strings.Count(logs.String(), "agent board relay: poll error:"),
		"the same failure on a replacement endpoint is a new endpoint-scoped state, not a duplicate log")
}

func TestRelayEvictedEndpointDeliveryStateIsPruned(t *testing.T) {
	source := &fakeMessageClient{hostID: "ssh:dev", sinceRows: []Row{
		{ID: "row-1", Team: "panemux", From: "worker", To: "orch@ssh:build", Body: "payload"},
	}}
	dest := &fakeMessageClient{hostID: "ssh:build", sendErr: errors.New("destination down")}
	endpoint := ""
	relay := NewRelay(RelayConfig{
		Team: "panemux", PollPageSize: 10, BackfillPageSize: 10,
		CurrentRouting: func() Routing {
			return Routing{
				Clients:   map[string]MessageClient{"ssh:dev": source, "ssh:build": dest},
				Endpoints: map[string]string{"ssh:dev": endpoint, "ssh:build": "destination-endpoint"},
			}
		},
	})

	for i := range maxEndpointCursorsPerHost + 1 {
		endpoint = fmt.Sprintf("endpoint-%d", i)
		require.ErrorContains(t, relay.Poll(context.Background()), "destination down")
	}

	relay.mu.Lock()
	byEndpoint := relay.sources["ssh:dev"]
	_, evictedRetained := byEndpoint["endpoint-0"]
	_, olderRetained := byEndpoint["endpoint-1"]
	currentState, currentRetained := byEndpoint["endpoint-8"]
	stateCount := len(byEndpoint)
	pendingLen := 0
	if currentState != nil {
		pendingLen = len(currentState.pending)
	}
	relay.mu.Unlock()

	assert.False(t, evictedRetained, "the endpoint evicted from cursor history must lose its retry state")
	assert.True(t, olderRetained, "an endpoint still inside cursor history must retain its retry state")
	assert.True(t, currentRetained, "the endpoint being polled must never be pruned")
	assert.Equal(t, maxEndpointCursorsPerHost, stateCount)
	assert.Equal(t, 1, pendingLen, "the current endpoint's failed head row must remain queued for retry")
}

func TestRelayOwnSendLedgerIsScopedToSourceEndpoint(t *testing.T) {
	source := &writingMessageClient{fakeMessageClient: &fakeMessageClient{hostID: "local"}}
	relay := newTestRelay(nil, nil)
	row := Row{ID: "row-1", Team: "panemux", From: "worker"}
	require.NoError(t, relay.sendDeliveryNotice(
		context.Background(), source, "endpoint-a", row, deliveryNoticeIncorrect, "notice",
	))
	systemRow := Row{ID: "notice-row", Team: "panemux", From: SystemID, To: "worker", Body: "notice"}
	validFrom := func(endpoint string) bool {
		return relay.validFromUsing("local", endpoint, systemRow, Routing{})
	}

	assert.False(t, validFrom("endpoint-b"),
		"a notice recorded for endpoint A must not authenticate a row read from replacement endpoint B")
	assert.True(t, validFrom("endpoint-a"),
		"the notice recorded for endpoint A must remain consumable on endpoint A")
}
