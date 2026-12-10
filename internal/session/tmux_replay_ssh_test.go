package session

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

// The SSH server runs the production attach command on a real local PTY;
// neither the SSH channel nor tmux's initial drawing is replaced by a mock.
func realTmuxSSHClient(t *testing.T, socket string, beforeExec func()) *ssh.Client {
	t.Helper()
	return realTmuxSSHClientWithLatency(t, socket, beforeExec, nil)
}

// latency, when set, delays every server-to-client byte to model a slow link's round trip.
func realTmuxSSHClientWithLatency(t *testing.T, socket string, beforeExec func(), latency *atomic.Int64) *ssh.Client {
	t.Helper()
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(testSSHSigner(t))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		raw, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		if latency != nil {
			raw = newLatencyConn(raw, latency)
		}
		conn, channels, requests, handshakeErr := ssh.NewServerConn(raw, cfg)
		if handshakeErr != nil {
			_ = raw.Close()
			return
		}
		defer conn.Close()
		go ssh.DiscardRequests(requests)
		for incoming := range channels {
			channel, requests, channelErr := incoming.Accept()
			if channelErr != nil {
				continue
			}
			go serveRealTmuxSSH(channel, requests, socket, beforeExec)
		}
	}()
	client, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{
		User: "tester", HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // ephemeral loopback server
		Timeout: time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func serveRealTmuxSSH(channel ssh.Channel, requests <-chan *ssh.Request, socket string, beforeExec func()) {
	var terminal *os.File
	var process *os.Process
	size := &pty.Winsize{Cols: 80, Rows: 24}
	defer func() {
		if terminal != nil {
			_ = terminal.Close()
		}
		if process != nil {
			_ = process.Kill()
		}
	}()
	for request := range requests {
		switch request.Type {
		case "pty-req":
			var payload struct { //nolint:govet // fieldalignment: SSH protocol field order
				Term             string
				Cols, Rows, X, Y uint32
				Modes            string
			}
			_ = ssh.Unmarshal(request.Payload, &payload)
			if payload.Cols > 65535 || payload.Rows > 65535 {
				_ = request.Reply(false, nil)
				continue
			}
			size.Cols, size.Rows = uint16(payload.Cols), uint16(payload.Rows)
			_ = request.Reply(true, nil)
		case "window-change":
			var payload struct{ Cols, Rows, X, Y uint32 }
			_ = ssh.Unmarshal(request.Payload, &payload)
			if payload.Cols > 65535 || payload.Rows > 65535 {
				continue
			}
			if terminal != nil {
				_ = pty.Setsize(terminal, &pty.Winsize{Cols: uint16(payload.Cols), Rows: uint16(payload.Rows)})
			}
		case "exec":
			var payload struct{ Command string }
			_ = ssh.Unmarshal(request.Payload, &payload)
			if !strings.HasPrefix(payload.Command, "tmux ") {
				_ = request.Reply(false, nil)
				continue
			}
			if beforeExec != nil && strings.Contains(payload.Command, "attach-session") {
				beforeExec()
			}
			terminal, process = startRealTmuxPTY(channel, request, socket, payload.Command, size)

		default:
			_ = request.Reply(false, nil)
		}
	}
}

func TestTmuxSSHReplayReusesConnectionAndRetiresAttach(t *testing.T) {
	skipRealTmuxInShort(t)
	socket := fmt.Sprintf("panemux-ssh-replay-%d", time.Now().UnixNano())
	tmux := func(args ...string) ([]byte, error) {
		return replayTmuxCommand(socket, args...).Output()
	}
	t.Cleanup(func() { _, _ = tmux("kill-server") })
	_, err := tmux("new-session", "-d", "-s", "replay", "printf SSH_SCREEN; cat")
	require.NoError(t, err)
	client := realTmuxSSHClient(t, socket, nil)
	s, err := newTmuxSSHAttachFromClient("ssh-replay", "replay", "replay", SSHConfig{}, client, nil)
	require.NoError(t, err)
	require.NoError(t, s.Resize(120, 40))
	mgr := NewManager()
	mgr.Add(s)
	defer mgr.CloseAll()
	_, updates, off, _ := mgr.Subscribe(s.ID())
	defer off()
	for range 2 {
		require.True(t, mgr.Replay(s.ID(), updates, func(data []byte) bool {
			require.Contains(t, string(data), "SSH_SCREEN")
			out, queryErr := tmux("list-clients", "-t", "=replay", "-F", "#{client_width}x#{client_height}")
			require.NoError(t, queryErr)
			require.Equal(t, "120x40\n120x40\n", string(out))
			return true
		}))
		require.Eventually(t, func() bool {
			out, queryErr := tmux("list-clients", "-t", "=replay", "-F", "#{client_pid}")
			return queryErr == nil && len(strings.Fields(string(out))) == 1
		}, time.Second, time.Millisecond)
	}
	_, err = s.Write([]byte("ssh-alive\n"))
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		select {
		case data := <-updates:
			return strings.Contains(string(data), "ssh-alive")
		default:
			return false
		}
	}, time.Second, time.Millisecond)
	require.NoError(t, checkTmuxSSHSession(client, "replay"), "transport remains usable after old channel closes")
}

func TestTmuxSSHReplayPreservesResizeDuringPreparation(t *testing.T) {
	skipRealTmuxInShort(t)
	socket := fmt.Sprintf("panemux-ssh-resize-%d", time.Now().UnixNano())
	tmux := func(args ...string) ([]byte, error) { return replayTmuxCommand(socket, args...).Output() }
	t.Cleanup(func() { _, _ = tmux("kill-server") })
	_, err := tmux("new-session", "-d", "-s", "replay", "cat")
	require.NoError(t, err)
	var original *TmuxSSHSession
	var attaches atomic.Int32
	resized := make(chan error, 1)
	client := realTmuxSSHClient(t, socket, func() {
		if attaches.Add(1) == 2 {
			resized <- original.Resize(150, 50)
		}
	})
	original, err = newTmuxSSHAttachFromClient("resize", "resize", "replay", SSHConfig{}, client, nil)
	require.NoError(t, err)
	require.NoError(t, original.Resize(100, 30))
	mgr := NewManager()
	mgr.Add(original)
	defer mgr.CloseAll()
	_, updates, off, _ := mgr.Subscribe(original.ID())
	defer off()
	require.True(t, mgr.Replay(original.ID(), updates, func([]byte) bool { return true }))
	require.NoError(t, <-resized)
	require.Eventually(t, func() bool {
		out, queryErr := tmux("list-clients", "-t", "=replay", "-F", "#{client_width}x#{client_height}")
		return queryErr == nil && string(out) == "150x50\n"
	}, time.Second, time.Millisecond)
}

func startRealTmuxPTY(channel ssh.Channel, request *ssh.Request, socket, command string,
	size *pty.Winsize,
) (*os.File, *os.Process) {
	// Only commands from the validated production constructors reach this test server.
	cmd := exec.Command("sh")
	cmd.Args = []string{"sh", "-c", "exec tmux -L '" + socket + "' " + strings.TrimPrefix(command, "tmux ")}
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	ptmx, err := pty.StartWithSize(cmd, size)
	if err != nil {
		_ = request.Reply(false, nil)
		_ = channel.Close()
		return nil, nil
	}
	_ = request.Reply(true, nil)
	go func() { _, _ = io.Copy(ptmx, channel) }()
	go func() {
		_, _ = io.Copy(channel, ptmx)
		status := uint32(0)
		if cmd.Wait() != nil {
			status = 1
		}
		_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
		_ = channel.Close()
	}()
	return ptmx, cmd.Process
}
