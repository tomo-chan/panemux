package session

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Issue #607: on a slow SSH link the fresh attach and its redraw outlast the
// replay deadline. The replay must still deliver the full screen and keep the
// pane's output flowing instead of failing and closing the viewer.
func TestTmuxSSHReplayOverSlowLinkKeepsThePaneLive(t *testing.T) {
	skipRealTmuxInShort(t)
	socket := fmt.Sprintf("panemux-ssh-slow-%d", time.Now().UnixNano())
	tmux := func(args ...string) ([]byte, error) { return replayTmuxCommand(socket, args...).Output() }
	t.Cleanup(func() { _, _ = tmux("kill-server") })
	_, err := tmux("new-session", "-d", "-s", "replay", "printf SLOW_SCREEN; cat")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		out, _ := tmux("capture-pane", "-p", "-t", "replay")
		return strings.Contains(string(out), "SLOW_SCREEN")
	}, 5*time.Second, time.Millisecond)
	var latency atomic.Int64
	client := realTmuxSSHClientWithLatency(t, socket, nil, &latency)
	s, err := newTmuxSSHAttachFromClient("ssh-slow", "slow", "replay", SSHConfig{}, client, nil)
	require.NoError(t, err)
	mgr := NewManager()
	mgr.Add(s)
	defer mgr.CloseAll()
	_, updates, off, _ := mgr.Subscribe(s.ID())
	defer off()
	// A fast replay installs a new attach; its redraw is the only copy of SLOW_SCREEN.
	var installed []byte
	require.True(t, mgr.Replay(s.ID(), updates, func(data []byte) bool { installed = data; return true }))
	require.Contains(t, string(installed), "SLOW_SCREEN")
	recorded, _ := mgr.Resync(s.ID(), updates)
	require.True(t, strings.HasPrefix(string(recorded), string(installed)),
		"the installed redraw seeds the recorded output")

	latency.Store(int64(2 * time.Second))
	var replayed []byte
	require.True(t, mgr.Replay(s.ID(), updates, func(data []byte) bool { replayed = data; return true }),
		"a slow redraw must not end the viewer's stream")
	require.Contains(t, string(replayed), "SLOW_SCREEN", "the fallback replays the last full screen")

	_, err = s.Write([]byte("typed-on-slow-link\n"))
	require.NoError(t, err)
	var echoed strings.Builder
	require.Eventually(t, func() bool {
		select {
		case data := <-updates:
			echoed.Write(data)
		default:
		}
		return strings.Contains(echoed.String(), "typed-on-slow-link")
	}, 10*time.Second, 5*time.Millisecond, "input typed after the slow replay must echo back")
}
