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

func TestTmuxReplayReplacesAttachAfterDelivery(t *testing.T) {
	socket := "panemux-replay-" + strings.ReplaceAll(t.Name(), "/", "-")
	previousOutput, previousCommand := tmuxLocalOutputFn, tmuxLocalCommandFn
	tmuxLocalOutputFn = func(args ...string) ([]byte, error) {
		return replayTmuxCommand(socket, args...).Output()
	}
	tmuxLocalCommandFn = func(args []string) *exec.Cmd {
		return replayTmuxCommand(socket, args...)
	}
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
	require.True(t, mgr.Replay(s.ID(), other, func(data []byte) bool {
		require.Contains(t, string(data), "REPLAY_SCREEN")
		out, queryErr := tmuxLocalOutputFn("list-clients", "-t", "=replay", "-F", "#{client_pid}")
		require.NoError(t, queryErr)
		require.Len(t, strings.Fields(string(out)), 1, "another viewer reuses the same generation snapshot")
		return true
	}))
	_, err = s.Write([]byte("still-alive\n"))
	require.NoError(t, err)
	require.Equal(t, StateConnected, s.State())
}

func TestTmuxReplayMissingSyncFailsWithoutRetiringOldAttach(t *testing.T) {
	previousCommand := tmuxLocalCommandFn
	// A PTY process with no synchronization capability must not complete replay.
	tmuxLocalCommandFn = func(args []string) *exec.Cmd {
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
	started := time.Now()
	sent := false
	require.False(t, mgr.Replay(s.ID(), updates, func([]byte) bool { sent = true; return true }))
	require.False(t, sent)
	require.Less(t, time.Since(started), 7*time.Second)
	require.Equal(t, StateConnected, s.State())
	_, err = s.Write([]byte("\x03"))
	require.NoError(t, err)
}

func replayTmuxCommand(socket string, args ...string) *exec.Cmd {
	cmd := exec.Command("tmux")
	cmd.Args = append([]string{"tmux", "-L", socket}, args...)
	return cmd
}
