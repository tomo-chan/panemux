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

func TestTmuxReplayMissingSyncFallsBackWithoutRetiringOldAttach(t *testing.T) {
	for _, tc := range []struct {
		replay *exec.Cmd
		name   string
	}{
		// A PTY process with no synchronization capability must not complete replay.
		{replay: exec.Command("/bin/sh", "-c", "printf no-sync; sleep 30"), name: "redraw never completes"},
		{replay: exec.Command("/bin/sh", "-c", "printf no-sync"), name: "redraw ends without completing"},
		{replay: exec.Command("/nonexistent/panemux-tmux"), name: "attach cannot start"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previousCommand := tmuxLocalCommandFn
			attaches := 0
			tmuxLocalCommandFn = func(args []string) *exec.Cmd {
				attaches++
				if attaches > 1 {
					return tc.replay
				}
				return exec.Command("/bin/sh", "-c", "printf no-sync; sleep 30")
			}
			previousOutput := tmuxLocalOutputFn
			tmuxLocalOutputFn = func(args ...string) ([]byte, error) { return nil, nil }
			t.Cleanup(func() { tmuxLocalCommandFn, tmuxLocalOutputFn = previousCommand, previousOutput })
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
			started := time.Now()
			var sent []byte
			require.True(t, mgr.Replay(s.ID(), updates, func(data []byte) bool { sent = data; return true }))
			require.Equal(t, "no-sync", string(sent), "the current attach's recorded output is replayed instead")
			require.Less(t, time.Since(started), 7*time.Second)
			require.Equal(t, StateConnected, s.State())
			_, err = s.Write([]byte("\x03"))
			require.NoError(t, err)
		})
	}
}

func replayTmuxCommand(socket string, args ...string) *exec.Cmd {
	cmd := exec.Command("tmux")
	cmd.Args = append([]string{"tmux", "-L", socket}, args...)
	return cmd
}
