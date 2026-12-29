package board

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// uuidRelayRow is one pane-a → pane-b row, the shape the relay tests drive
// across hosts.
func uuidRelayRow(id, body string) Row {
	return Row{ID: id, Host: "host-a", Team: "panemux", From: "pane-a", To: "pane-b", Body: body}
}

// Real UUIDv7 ids captured from message transport 1.2.0. All four were written in the
// same millisecond, so they share the `01a02760-c340` prefix and differ only
// in random bits: sorting them as strings gives a DIFFERENT order than the
// one api.sh returned. Any comparison-based cursor is therefore wrong, not
// merely fragile.
var uuidIDs = []string{
	"01a02760-c340-7ec7-8f18-071cce739579",
	"01a02760-c340-7ae0-81eb-31430e02886a",
	"01a02760-c340-711a-8382-1825710d6878",
	"01a02760-c340-72ff-839b-0498652568bb",
}

// TestRelayPollAdvancesCursorAcrossUUIDRows is the end-to-end shape of the
// bug: with UUID ids, a second poll that brings no new rows must relay
// nothing. Before the fix it re-relayed the entire window on every tick,
// forever, because no UUID parsed as the integer the cursor compared.
func TestRelayPollAdvancesCursorAcrossUUIDRows(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		uuidRelayRow(uuidIDs[0], "one"),
		uuidRelayRow(uuidIDs[1], "two"),
	}}
	hostB := &fakeMessageClient{hostID: "host-b"}

	r := newTestRelay(
		map[string]MessageClient{"host-a": hostA, "host-b": hostB},
		map[string]string{"pane-a": "host-a", "pane-b": "host-b"})

	require.NoError(t, r.Poll(context.Background()))
	require.Len(t, hostB.sendCalls, 2, "first poll relays both rows to the destination host")

	require.NoError(t, r.Poll(context.Background()))
	assert.Len(t, hostB.sendCalls, 2, "second poll must relay nothing: the cursor advanced past both rows")
}

// TestRelayPollCursorMissingFromHistoryStopsAsPossibleLoss pins the opaque-ID
// shape of cursor loss: even when the missing token does not sort like an
// integer, backward pagination reaches the oldest available row without
// finding it. The relay must stop instead of guessing a new position.
func TestRelayPollCursorMissingFromHistoryStopsAsPossibleLoss(t *testing.T) {
	hostA := &fakeMessageClient{hostID: "host-a", sinceRows: []Row{
		uuidRelayRow(uuidIDs[2], "one"),
		uuidRelayRow(uuidIDs[3], "two"),
	}}
	hostB := &fakeMessageClient{hostID: "host-b"}
	r := newTestRelay(
		map[string]MessageClient{"host-a": hostA, "host-b": hostB},
		map[string]string{"pane-a": "host-a", "pane-b": "host-b"})
	r.LoadCursors([]CursorEntry{{Host: "host-a", Team: "panemux", Cursor: "missing-cursor"}})

	require.ErrorContains(t, r.Poll(context.Background()), "possible loss")
	assert.Empty(t, hostB.sendCalls, "an unresolvable cursor must not be skipped or replayed as if it were a cold start")
	assert.True(t, r.DeliveryStatus().PossibleLoss)
}
