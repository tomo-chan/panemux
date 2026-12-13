package session

import (
	"os/exec"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTmuxInitialRedrawBoundaries(t *testing.T) {
	for _, markers := range [][2]string{
		{"\x1b[?2026h", "\x1b[?2026l"},
		{"\x1bP=1s\x1b\\", "\x1bP=2s\x1b\\"},
	} {
		complete := markers[0] + "SCREEN" + markers[1]
		data, err := readTmuxRedraw(iotest.OneByteReader(strings.NewReader(complete)))
		require.NoError(t, err)
		require.Equal(t, complete, string(data))
		for _, incomplete := range []string{
			markers[1] + markers[0],
			strings.Repeat("x", tmuxReplayLimit) + complete,
		} {
			data, err = readTmuxRedraw(strings.NewReader(incomplete))
			require.Error(t, err, "only an end after this generation's start and within its byte limit completes replay")
			require.Empty(t, data)
		}
	}
}

func skipRealTmuxInShort(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping real tmux test in -short mode")
	}
}

func TestTmuxReplayReplacesAttachAfterDelivery(t *testing.T) {
	skipRealTmuxInShort(t)
	socket := "panemux-replay-" + strings.ReplaceAll(t.Name(), "/", "-")
	previousOutput, previousCommand := tmuxLocalOutputFn, tmuxLocalCommandFn
	tmuxLocalOutputFn = func(args ...string) ([]byte, error) { return replayTmuxCommand(socket, args...).Output() }
	tmuxLocalCommandFn = func(args []string) *exec.Cmd { return replayTmuxCommand(socket, args...) }
	t.Cleanup(func() {
		_ = exec.Command("tmux", "-L", socket, "kill-server").Run()
		tmuxLocalOutputFn, tmuxLocalCommandFn = previousOutput, previousCommand
	})
	_, err := tmuxLocalOutputFn("new-session", "-d", "-s", "replay", "printf REPLAY_SCREEN; cat")
	require.NoError(t, err)
	s, err := NewTmuxLocalAttach("replay", "replay", "replay")
	require.NoError(t, err)
	require.NoError(t, s.Resize(120, 40))
	mgr := NewManager()
	mgr.Add(s)
	defer mgr.CloseAll()
	_, updates, off, ok := mgr.Subscribe(s.ID())
	require.True(t, ok)
	defer off()
	_, other, offOther, _ := mgr.Subscribe(s.ID())
	defer offOther()
	require.Eventually(t, func() bool {
		out, queryErr := tmuxLocalOutputFn("list-clients", "-t", "=replay", "-F", "#{client_pid}")
		return queryErr == nil && len(strings.Fields(string(out))) == 1
	}, time.Second, time.Millisecond)
	require.True(t, mgr.Replay(s.ID(), updates, func(data []byte) bool {
		require.Contains(t, string(data), "REPLAY_SCREEN")
		assertReplayAllowsSubscription(t, mgr, s.ID())
		sizes, queryErr := tmuxLocalOutputFn("list-clients", "-t", "=replay", "-F", "#{client_width}x#{client_height}")
		require.NoError(t, queryErr)
		require.Equal(t, "120x40\n120x40\n", string(sizes))
		out, queryErr := tmuxLocalOutputFn("list-clients", "-t", "=replay", "-F", "#{client_pid}")
		require.NoError(t, queryErr)
		require.Len(t, strings.Fields(string(out)), 2, "old attach must survive delivery")
		return true
	}))
	require.Eventually(t, func() bool {
		out, queryErr := tmuxLocalOutputFn("list-clients", "-t", "=replay", "-F", "#{client_pid}")
		return queryErr == nil && len(strings.Fields(string(out))) == 1
	}, time.Second, time.Millisecond)
	select {
	case data := <-other:
		require.Nil(t, data, "other viewer must receive snapshot invalidation before live output")
	case <-time.After(time.Second):
		t.Fatal("other viewer did not receive snapshot invalidation")
	}
	require.True(t, mgr.Replay(s.ID(), other, func(data []byte) bool {
		require.Contains(t, string(data), "REPLAY_SCREEN")
		assertReplayAllowsSubscription(t, mgr, s.ID())
		out, queryErr := tmuxLocalOutputFn("list-clients", "-t", "=replay", "-F", "#{client_pid}")
		require.NoError(t, queryErr)
		require.Len(t, strings.Fields(string(out)), 1, "another viewer reuses the same generation snapshot")
		return true
	}))
	require.False(t, mgr.Replay(s.ID(), updates, func([]byte) bool { return false }),
		"a failed viewer send must report failure without closing the installed attach")
	_, err = s.Write([]byte("still-alive\n"))
	require.NoError(t, err)
	require.Equal(t, StateConnected, s.State())
}

func assertReplayAllowsSubscription(t *testing.T, mgr *Manager, id string) {
	t.Helper()
	available := make(chan struct{})
	go func() {
		_, _, unsubscribe, subscribed := mgr.Subscribe(id)
		if subscribed {
			unsubscribe()
		}
		close(available)
	}()
	select {
	case <-available:
	case <-time.After(time.Second):
		t.Error("slow replay delivery blocks other viewers")
	}
}

func TestTmuxReplayPreservesResizeDuringPreparation(t *testing.T) {
	skipRealTmuxInShort(t)
	socket := "panemux-resize-replay"
	previousOutput, previousCommand := tmuxLocalOutputFn, tmuxLocalCommandFn
	tmuxLocalOutputFn = func(args ...string) ([]byte, error) { return replayTmuxCommand(socket, args...).Output() }
	var original *TmuxLocalSession
	tmuxLocalCommandFn = func(args []string) *exec.Cmd {
		if original != nil {
			require.NoError(t, original.Resize(150, 50))
		}
		return replayTmuxCommand(socket, args...)
	}
	t.Cleanup(func() {
		_ = replayTmuxCommand(socket, "kill-server").Run()
		tmuxLocalOutputFn, tmuxLocalCommandFn = previousOutput, previousCommand
	})
	_, err := tmuxLocalOutputFn("new-session", "-d", "-s", "replay", "cat")
	require.NoError(t, err)
	original, err = NewTmuxLocalAttach("resize", "resize", "replay")
	require.NoError(t, err)
	require.NoError(t, original.Resize(100, 30))
	mgr := NewManager()
	mgr.Add(original)
	defer mgr.CloseAll()
	_, updates, off, _ := mgr.Subscribe(original.ID())
	defer off()
	require.True(t, mgr.Replay(original.ID(), updates, func([]byte) bool { return true }))
	require.Eventually(t, func() bool {
		out, queryErr := tmuxLocalOutputFn("list-clients", "-t", "=replay", "-F", "#{client_width}x#{client_height}")
		return queryErr == nil && string(out) == "150x50\n"
	}, time.Second, time.Millisecond, "replacement must retain resize received after its dimensions were captured")
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_ = original.Resize(150, 50)
			}
		}
	}()
	defer func() { close(stop); <-done }()
	for range 3 {
		require.True(t, mgr.Replay(original.ID(), updates, func([]byte) bool { return true }))
	}
}

// installFakeTmuxAttaches makes the nth attach run attaches[n-1], or a missing
// binary once the list runs out, and reports how many attaches have started.
func installFakeTmuxAttaches(t *testing.T, attaches ...string) func() int {
	t.Helper()
	previousCommand, previousOutput := tmuxLocalCommandFn, tmuxLocalOutputFn
	started := 0
	tmuxLocalCommandFn = func([]string) *exec.Cmd {
		started++
		if started > len(attaches) {
			return exec.Command("/nonexistent/panemux-tmux")
		}
		return exec.Command("/bin/sh", "-c", attaches[started-1]) //nolint:gosec // fixed scripts from this file
	}
	tmuxLocalOutputFn = func(...string) ([]byte, error) { return nil, nil }
	t.Cleanup(func() { tmuxLocalCommandFn, tmuxLocalOutputFn = previousCommand, previousOutput })
	return func() int { return started }
}

func setReplayClock(t *testing.T, now time.Time) *time.Time {
	t.Helper()
	previous := tmuxReplayNow
	clock := now
	tmuxReplayNow = func() time.Time { return clock }
	t.Cleanup(func() { tmuxReplayNow = previous })
	return &clock
}

func TestTmuxReplayMissingSyncFallsBackWithoutRetiringOldAttach(t *testing.T) {
	require.Equal(t, 5*time.Second, tmuxReplayTimeout, "the production replay timeout")
	previousTimeout := tmuxReplayTimeout
	tmuxReplayTimeout = 300 * time.Millisecond
	t.Cleanup(func() { tmuxReplayTimeout = previousTimeout })
	for _, tc := range []struct {
		replay string
		name   string
		reason string
	}{
		// A PTY process with no synchronization capability must not complete replay.
		{replay: "printf no-sync; sleep 30", name: "redraw never completes",
			reason: "redraw did not complete within 300ms"},
		{replay: "printf no-sync", name: "redraw ends without completing",
			reason: "redraw ended before completing (tmux 3.2+ is required)"},
		{replay: "", name: "attach cannot start", reason: "new attach failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attaches := []string{"printf no-sync; sleep 30"}
			if tc.replay != "" {
				attaches = append(attaches, tc.replay)
			}
			started := installFakeTmuxAttaches(t, attaches...)
			clock := setReplayClock(t, time.Unix(1_000_000, 0))
			logs := captureLog(t)
			s, err := NewTmuxLocalAttach("timeout", "timeout", "timeout")
			require.NoError(t, err)
			mgr := NewManager()
			mgr.Add(s)
			defer mgr.CloseAll()
			_, updates, off, _ := mgr.Subscribe(s.ID())
			defer off()
			require.Eventually(t, func() bool {
				recorded, _ := mgr.Resync(s.ID(), updates)
				return string(recorded) == "no-sync"
			}, 5*time.Second, time.Millisecond)
			replay := func() string {
				var sent []byte
				require.True(t, mgr.Replay(s.ID(), updates, func(data []byte) bool { sent = data; return true }))
				return string(sent)
			}
			startedAt := time.Now()
			require.Equal(t, "no-sync", replay(), "the current attach's recorded output is replayed instead")
			require.Less(t, time.Since(startedAt), tmuxReplayTimeout+2*time.Second)
			require.Equal(t, 2, started())
			require.Contains(t, logs.String(), "session timeout tmux replay uses recorded output")
			require.Contains(t, logs.String(), tc.reason)

			*clock = clock.Add(tmuxReplayRetryDelay - time.Second)
			startedAt = time.Now()
			require.Equal(t, "no-sync", replay())
			require.Equal(t, 2, started(), "a recent failure skips the new attach")
			require.Less(t, time.Since(startedAt), time.Second)

			*clock = clock.Add(time.Second)
			require.Equal(t, "no-sync", replay())
			require.Equal(t, 3, started(), "the retry delay has passed")
			require.Equal(t, StateConnected, s.State())
			_, err = s.Write([]byte("\x03"))
			require.NoError(t, err)
		})
	}
}

// Issue #607: on a slow link the attach is never replaced, so a long-running
// pane's output soon exceeds the recorded window. The fallback must still
// restore the modes the browser's reset clears, or wheel scrolls stop
// reaching tmux. The modes are set only in output the window has dropped.
func TestTmuxReplayRecordedOutputKeepsModesPastTheHistoryLimit(t *testing.T) {
	const flood = "head -c 300000 /dev/zero | tr '\\0' x; sleep 30"
	for _, tc := range []struct {
		name     string
		attaches []string
		install  bool
	}{
		{
			// The reported state: no replacement has ever succeeded.
			name:     "generation 0 without a redraw",
			attaches: []string{"printf '\\033[?1006h\\033[?2004h'; " + flood},
		},
		{
			name: "after an installed redraw",
			attaches: []string{"sleep 30",
				"printf '\\033[?1049h\\033[?1000h\\033[?2026hSCREEN\\033[?2026l'; sleep 0.5; " +
					"printf '\\033[?1006h\\033[?2004h'; " + flood},
			install: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installFakeTmuxAttaches(t, tc.attaches...)
			s, err := NewTmuxLocalAttach("modes", "modes", "modes")
			require.NoError(t, err)
			mgr := NewManager()
			mgr.Add(s)
			defer mgr.CloseAll()
			_, updates, off, _ := mgr.Subscribe(s.ID())
			defer off()
			var installed []byte
			if tc.install {
				require.True(t, mgr.Replay(s.ID(), updates, func(data []byte) bool { installed = data; return true }))
				require.NotContains(t, string(installed), "\x1b[?1006h")
			}
			require.Eventually(t, func() bool {
				recorded, _ := mgr.Resync(s.ID(), updates)
				return len(recorded) == sessionReplayLimitBytes && !strings.Contains(string(recorded), "\x1b")
			}, 5*time.Second, time.Millisecond)

			var sent []byte
			require.True(t, mgr.Replay(s.ID(), updates, func(data []byte) bool { sent = data; return true }))
			require.Equal(t, string(installed)+"\x1b[?1006h\x1b[?2004h",
				string(sent[:len(sent)-sessionReplayLimitBytes]),
				"the last redraw, then the modes the dropped output set, precede the window")
			require.Equal(t, strings.Repeat("x", sessionReplayLimitBytes), string(sent[len(sent)-sessionReplayLimitBytes:]))
		})
	}
}

func replayTmuxCommand(socket string, args ...string) *exec.Cmd {
	cmd := exec.Command("tmux")
	cmd.Args = append([]string{"tmux", "-L", socket}, args...)
	return cmd
}
