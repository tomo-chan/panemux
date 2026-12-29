package board

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func identityRelay() (*Relay, map[string]*fakeMessageClient) {
	fakes := map[string]*fakeMessageClient{}
	clients := map[string]MessageClient{}
	for _, h := range []string{"local", "ssh:build", "ssh:local"} {
		fakes[h] = &fakeMessageClient{hostID: h}
		clients[h] = fakes[h]
	}
	return newTestRelay(clients, map[string]string{"pane-a": "local", "pane-b": "ssh:build"}), fakes
}

func TestRelay_IdentityRoutes(t *testing.T) {
	for _, tc := range []struct{ source, from, to, dest, sendFrom, sendTo string }{
		{"local", "orch", "impl@ssh:build", "ssh:build", "orch@local", "impl"},
		{"ssh:build", "impl", "orch@local", "local", "impl@ssh:build", "orch"},
		{"local", "same", "same", "", "", ""},
		{"ssh:build", "same", "same", "", "", ""},
		{"local", "same", "same@ssh:build", "ssh:build", "same@local", "same"},
		{"ssh:build", "same", "same@local", "local", "same@ssh:build", "same"},
		{"local", "same", "same@local", "local", "same@local", "same"},
		{"local", "same", "same@ssh:local", "ssh:local", "same@local", "same"},
		{"ssh:local", "same", "same@local", "local", "same@ssh:local", "same"},
		{"local", "pane-a", "pane-b", "ssh:build", "pane-a@local", "pane-b"},
		{"ssh:build", "pane-b", "pane-a", "local", "pane-b@ssh:build", "pane-a"},
	} {
		t.Run(tc.source+"/"+tc.to, func(t *testing.T) {
			r, hosts := identityRelay()
			row := Row{ID: "1", Host: "untrusted", Team: "panemux", From: tc.from, To: tc.to, Body: "hello $() '世界'"}
			hosts[tc.source].sinceRows = []Row{row}
			require.NoError(t, r.Poll(context.Background()))
			for h, c := range hosts {
				if h == tc.dest {
					require.Equal(t, []sentMessage{{"panemux", tc.sendFrom, tc.sendTo, row.Body}}, c.sendCalls)
					// Observe the copy on its destination; it must never be relayed again.
					c.sinceRows = append(c.sinceRows, Row{
						ID: "copy", Team: row.Team, From: tc.sendFrom, To: tc.sendTo, Body: row.Body,
					})
					require.NoError(t, r.Poll(context.Background()))
					assert.Len(t, c.sendCalls, 1)
				} else {
					assert.Empty(t, c.sendCalls)
				}
			}
		})
	}
}

func TestRelay_IdentityRejection(t *testing.T) {
	for _, tc := range []struct{ team, from, to string }{
		{"other", "worker", "_system"}, {"panemux", "x@local", "_system"},
		{"panemux", "x@ssh:build", "pane-a"}, {"panemux", "pane-b", "pane-a"},
		{"panemux", "$(id)", "_system"}, {"panemux", "", "worker"},
		{"panemux", "worker", "_system@local"}, {"panemux", "worker", "x@ssh:unknown"},
		{"panemux", "worker", "x@ssh:"}, {"panemux", "worker", "x@local@local"},
		{"panemux", "worker", "$(id)"}, {"panemux", SystemID, "worker"},
	} {
		t.Run(tc.team+"/"+tc.from+"/"+tc.to, func(t *testing.T) {
			r, hosts := identityRelay()
			hosts["local"].sinceRows = []Row{{ID: "1", Team: tc.team, From: tc.from, To: tc.to,
				Body: `{"kind":"board_status","state":"working"}`}}
			require.NoError(t, r.Poll(context.Background()))
			for h, c := range hosts {
				if tc.to == "x@ssh:unknown" && h == "local" {
					require.Len(t, c.sendCalls, 1, "an unknown host must produce an immediate non-delivery notice")
					assert.Equal(t, SystemID, c.sendCalls[0].From)
					assert.Equal(t, tc.from, c.sendCalls[0].To)
					continue
				}
				assert.Empty(t, c.sendCalls)
			}
			assert.Equal(t, "1", testRelayCursor(r, "local"), "rejected rows still advance the cursor")
		})
	}
}

func TestRelay_PaneFreeSenderToLegacyPaneDoesNotDuplicateDelivery(t *testing.T) {
	r, hosts := identityRelay()
	ctx := context.Background()
	hosts["local"].sinceRows = []Row{{ID: "1", Team: "panemux", From: "worker", To: "pane-b", Body: "hi"}}
	require.NoError(t, r.Poll(ctx))
	require.Equal(t, []sentMessage{{"panemux", "worker@local", "pane-b", "hi"}}, hosts["ssh:build"].sendCalls)
	hosts["ssh:build"].sinceRows = []Row{{ID: "2", Team: "panemux", From: "worker@local", To: "pane-b", Body: "hi"}}
	require.NoError(t, r.Poll(ctx))
	assert.Len(t, hosts["ssh:build"].sendCalls, 1, "the forwarded copy must not be delivered again")
	hosts["ssh:build"].sinceRows = append(hosts["ssh:build"].sinceRows,
		Row{ID: "3", Team: "panemux", From: "pane-b", To: "worker@local", Body: "reply"})
	require.NoError(t, r.Poll(ctx))
	require.Equal(t, []sentMessage{{"panemux", "pane-b@ssh:build", "worker", "reply"}}, hosts["local"].sendCalls)
}

func TestRelay_QualifiedDestinationPausePreservesSourceBatch(t *testing.T) {
	source := &fakeMessageClient{hostID: "local", sinceRows: []Row{
		{ID: "1", Team: "panemux", From: "worker", To: "worker@ssh:build", Body: "hi"},
	}}
	dest := &pausingClient{fakeMessageClient: &fakeMessageClient{hostID: "ssh:build"}, paused: true}
	r := newTestRelay(map[string]MessageClient{"local": source, "ssh:build": dest}, nil)
	require.ErrorContains(t, r.Poll(context.Background()), "updating")
	assert.Empty(t, dest.sendCalls)
	assert.Empty(t, testRelayCursor(r, "local"))
	dest.paused = false
	require.NoError(t, r.Poll(context.Background()))
	assert.Len(t, dest.sendCalls, 1)
	assert.Equal(t, "1", testRelayCursor(r, "local"))
}

func TestRelayDelayedPaneCopySurvivesRoutingChanges(t *testing.T) {
	for _, sourceOwner := range []string{"", "ssh:build"} {
		for _, recipientOwner := range []string{"ssh:build", "local"} {
			for _, restart := range []bool{false, true} {
				t.Run(fmt.Sprintf("source=%s/recipient=%s/restart=%v", sourceOwner, recipientOwner, restart), func(t *testing.T) {
					r, hosts := identityRelay()
					panes := map[string]string{"pane-a": "local", "pane-b": "ssh:build"}
					cfg := RelayConfig{Team: "panemux", Clients: r.clients, CurrentRouting: func() Routing {
						return Routing{PaneHosts: panes, Clients: r.clients}
					}, PollPageSize: 100, BackfillPageSize: 1000}
					r = NewRelay(cfg)
					hosts["local"].sinceRows = []Row{{ID: "original", Team: "panemux", From: "pane-a", To: "pane-b", Body: "pending"}}
					hosts["ssh:build"].sinceErr = errors.New("disconnected")
					require.ErrorContains(t, r.Poll(context.Background()), "disconnected")
					require.Len(t, hosts["ssh:build"].sendCalls, 1)
					forwarded := hosts["ssh:build"].sendCalls[0]
					// Only now does the previously unread destination copy become readable.
					hosts["ssh:build"].sinceRows = []Row{{
						ID: "copy", Team: forwarded.Team, From: forwarded.From, To: forwarded.To, Body: forwarded.Body,
					}}
					hosts["ssh:build"].sinceErr = nil
					delete(panes, "pane-a")
					if sourceOwner != "" {
						panes["pane-a"] = sourceOwner
					}
					panes["pane-b"] = recipientOwner
					if restart {
						cursors := r.Cursors()
						r = NewRelay(cfg)
						r.LoadCursors(cursors)
					}
					require.NoError(t, r.Poll(context.Background()))
					require.NoError(t, r.Poll(context.Background()))
					assert.Empty(t, hosts["local"].sendCalls, "the copy must not bounce to the moved recipient")
					assert.Len(t, hosts["ssh:build"].sendCalls, 1)
					assert.Equal(t, "copy", testRelayCursor(r, "ssh:build"), "rejected copies still advance the cursor")
					assert.Equal(t, "pane-a@local", forwarded.From)
				})
			}
		}
	}
}

func TestRelayBarePaneRecipientReplyUsesQualifiedSender(t *testing.T) {
	for _, sender := range []string{"pane-a", "worker"} {
		t.Run(sender, func(t *testing.T) {
			r, hosts := identityRelay()
			hosts["local"].sinceRows = []Row{{ID: "1", Team: "panemux", From: sender, To: "pane-b", Body: "request"}}
			require.NoError(t, r.Poll(context.Background()))
			require.Len(t, hosts["ssh:build"].sendCalls, 1)
			forwarded := hosts["ssh:build"].sendCalls[0]
			require.Equal(t, sender+"@local", forwarded.From)
			require.Equal(t, "pane-b", forwarded.To, "bare pane destination routing is preserved")
			hosts["ssh:build"].sinceRows = []Row{
				{ID: "copy", Team: forwarded.Team, From: forwarded.From, To: forwarded.To, Body: forwarded.Body},
				{ID: "reply", Team: "panemux", From: "pane-b", To: forwarded.From, Body: "reply"},
			}
			require.NoError(t, r.Poll(context.Background()))
			require.Equal(t, []sentMessage{{"panemux", "pane-b@ssh:build", sender, "reply"}}, hosts["local"].sendCalls)
		})
	}
}
