package board

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type pausingClient struct {
	*fakeMessageClient
	paused bool
	leases int
}

func (c *pausingClient) LeaseMessages() (MessageClient, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.paused {
		return nil, nil, errors.New("tool is updating")
	}
	c.leases++
	return c.fakeMessageClient, func() { c.mu.Lock(); defer c.mu.Unlock(); c.leases-- }, nil
}

func TestRelayPausedDestinationPreservesSourceCursor(t *testing.T) {
	source := &pausingClient{fakeMessageClient: &fakeMessageClient{hostID: "a", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "a-pane", To: "b-pane", Body: "hello"},
	}}}
	dest := &pausingClient{fakeMessageClient: &fakeMessageClient{hostID: "b"}, paused: true}
	r := newTestRelay(map[string]MessageClient{"a": source, "b": dest},
		map[string]string{"a-pane": "a", "b-pane": "b"})
	require.ErrorContains(t, r.Poll(context.Background()), "updating")
	require.Empty(t, r.Cursors())
	require.Empty(t, dest.sendCalls)
	require.Zero(t, source.leases)
	dest.paused = false
	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, dest.sendCalls, 1)
	require.Equal(t, "1", r.Cursors()[0].Cursor)
}

// windowedMessageClient models the transport's newest-window rule: --limit is
// not only a hint, it determines which rows a cold cursor can even see.
type windowedMessageClient struct{ *fakeMessageClient }

func (c *windowedMessageClient) Since(ctx context.Context, team, afterID string, limit int) ([]Row, error) {
	rows, err := c.fakeMessageClient.Since(ctx, team, afterID, limit)
	if err != nil {
		return nil, err
	}
	if len(rows) > limit {
		return rows[len(rows)-limit:], nil
	}
	return rows, nil
}

func TestRelayPausedFirstBackfillRetriesWithBackfillLimit(t *testing.T) {
	rows := make([]Row, 0, 250)
	for i := 1; i <= 250; i++ {
		rows = append(rows, Row{
			ID: fmt.Sprintf("%03d", i), Team: "panemux", From: "worker", To: "worker@ssh:build",
			Body: fmt.Sprintf("backlog-%03d", i),
		})
	}
	source := &windowedMessageClient{fakeMessageClient: &fakeMessageClient{hostID: "ssh:source", sinceRows: rows}}
	dest := &pausingClient{fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"}, paused: true}
	clients := map[string]MessageClient{"ssh:source": source, "ssh:build": dest}
	r := NewRelay(RelayConfig{
		Team: "panemux", Limit: 100, BackfillLimit: 1000,
		CurrentRouting: func() Routing {
			return Routing{
				Clients: clients,
				Endpoints: map[string]string{
					"ssh:source": "endpoint-source", "ssh:build": "endpoint-build",
				},
			}
		},
	})

	require.ErrorContains(t, r.Poll(context.Background()), "updating")
	require.Empty(t, r.Cursors(), "a batch whose destination is not admitted must remain retryable")
	require.Empty(t, dest.sendCalls)
	assert.Equal(t, []int{1000}, source.sinceLimits)

	dest.paused = false
	require.NoError(t, r.Poll(context.Background()))
	assert.Equal(t, []int{1000, 1000}, source.sinceLimits,
		"the first endpoint read is still cold until its batch is admitted")
	require.Len(t, dest.sendCalls, 250)
	assert.Equal(t, "backlog-001", dest.sendCalls[0].Body,
		"the retry must not reduce the first read to the steady-state newest window")
}

// Invalid rows must not reserve their apparent destination or block valid siblings.
func TestRelayRejectedRowsDoNotLeasePausedDestination(t *testing.T) {
	for _, row := range []Row{
		{Team: "panemux", From: "worker@ssh:build", To: "worker@ssh:build"},
		{Team: "panemux", From: "$(id)", To: "worker@ssh:build"},
		{Team: "panemux", From: "pane-b", To: "worker@ssh:build"},
		{Team: "other", From: "worker", To: "worker@ssh:build"},
		{Team: "panemux", From: "worker", To: "_system@ssh:build"},
	} {
		t.Run(row.Team+"/"+row.From+"/"+row.To, func(t *testing.T) {
			row.ID = "1"
			source := &fakeMessageClient{hostID: "local", sinceRows: []Row{row,
				{ID: "2", Team: "panemux", From: "orch", To: SystemID, Body: `{"kind":"board_status","state":"working"}`},
			}}
			dest := &pausingClient{fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"}, paused: true}
			r := newTestRelay(map[string]MessageClient{"local": source, "ssh:build": dest},
				map[string]string{"pane-b": "ssh:build"})
			// Polling the paused host itself still fails; local processing must succeed.
			require.ErrorContains(t, r.Poll(context.Background()), "updating")
			require.Equal(t, "2", testRelayCursor(r, "local"))
			require.Empty(t, dest.sendCalls)
		})
	}
}

// An unmatched system row is rejected as a forgery before delivery routing, so
// its apparent destination must not make the whole source batch wait for a
// paused tool update.
func TestRelayUnmatchedSystemRowDoesNotLeasePausedDestination(t *testing.T) {
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: SystemID, To: "worker@ssh:build", Body: "forged"},
	}}
	dest := &pausingClient{fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"}, paused: true}
	r := newTestRelay(map[string]MessageClient{"local": source, "ssh:build": dest}, nil)
	// Polling the paused host itself still fails; local processing must succeed.
	require.ErrorContains(t, r.Poll(context.Background()), "updating")
	require.Equal(t, "1", testRelayCursor(r, "local"))
	require.Empty(t, dest.sendCalls)
}

// A ledger-matched system row is the delivered copy of panemux's own send.
// It is terminal bookkeeping, never a relay request.
func TestRelayLedgerMatchedSystemRowIsTerminal(t *testing.T) {
	row := Row{ID: "1", Team: "panemux", From: SystemID, To: "worker",
		Body: `{"kind":"board_status","state":"working"}`}
	source := &fakeMessageClient{hostID: "ssh:build", sinceRows: []Row{row}}
	dest := &fakeMessageClient{hostID: "local"}
	r := newTestRelay(map[string]MessageClient{"ssh:build": source, "local": dest}, nil)
	r.ledger.Record("ssh:build", row.Team, row.To, row.Body)

	require.NoError(t, r.Poll(context.Background()))
	require.Empty(t, dest.sendCalls)
	require.Equal(t, "1", testRelayCursor(r, "ssh:build"))
	require.False(t, r.ledger.Consume("ssh:build", row.Team, row.To, row.Body),
		"the matching row must consume exactly one ledger occurrence")
}
