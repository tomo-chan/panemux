package session

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestCommandConnRunReturnsStdoutOverARealExecChannel(t *testing.T) {
	client, transport := startSessionTestSSHServer(t, func(command string) testSSHResponse {
		if command == "sh -s" {
			return testSSHResponse{stdout: "collected\n"}
		}
		return testSSHResponse{stderr: "unexpected command", status: 1}
	})
	conn := newCommandConn(client, nil)
	t.Cleanup(func() { _ = conn.Close() })

	out, err := conn.Run(context.Background(), "sh -s", strings.NewReader("echo collected\n"))
	require.NoError(t, err)
	assert.Equal(t, "collected\n", string(out))
	commands, _ := transport.snapshot()
	assert.Equal(t, []string{"sh -s"}, commands)
	transport.mu.Lock()
	defer transport.mu.Unlock()
	assert.Equal(t, []string{"echo collected\n"}, transport.stdins)
}

func TestCommandConnRunReportsACommandFailureAsAnExitStatus(t *testing.T) {
	client, _ := startSessionTestSSHServer(t, func(string) testSSHResponse {
		return testSSHResponse{stdout: "partial", status: 3}
	})
	conn := newCommandConn(client, nil)
	t.Cleanup(func() { _ = conn.Close() })

	out, err := conn.Run(context.Background(), "false", nil)
	var exit interface{ ExitStatus() int }
	require.ErrorAs(t, err, &exit)
	assert.Equal(t, 3, exit.ExitStatus())
	assert.Equal(t, "partial", string(out))
}

// A login shell's rc or a bootstrap failure reports only on stderr; a failed
// command carries its tail so the caller can show why (issue #537).
func TestCommandConnRunAttachesStderrTailToAFailure(t *testing.T) {
	long := strings.Repeat("x", commandStderrTail) + "\nbash: node: command not found\n"
	client, _ := startSessionTestSSHServer(t, func(command string) testSSHResponse {
		if command == "ok" {
			return testSSHResponse{stdout: "fine", stderr: "warning only"}
		}
		return testSSHResponse{stdout: "partial", stderr: long, status: 127}
	})
	conn := newCommandConn(client, nil)
	t.Cleanup(func() { _ = conn.Close() })

	out, err := conn.Run(context.Background(), "fail", nil)
	var exit *ssh.ExitError
	require.ErrorAs(t, err, &exit)
	assert.Equal(t, 127, exit.ExitStatus())
	assert.Equal(t, "partial", string(out), "stdout stays the only output")
	assert.Contains(t, err.Error(), "bash: node: command not found")
	assert.Less(t, len(err.Error()), commandStderrTail+len(exit.Error())+16, "only the tail is kept")

	out, err = conn.Run(context.Background(), "ok", nil)
	require.NoError(t, err)
	assert.Equal(t, "fine", string(out), "stderr never joins a successful result")
}

func TestTailWriterBoundsLargeWritesAndSkipsSplitUTF8(t *testing.T) {
	var w tailWriter
	// A single write larger than commandStderrTail keeps only the tail and
	// drops leading UTF-8 continuation bytes left after slicing.
	prefix := strings.Repeat("あ", commandStderrTail)
	_, err := w.Write([]byte(prefix + "tail"))
	require.NoError(t, err)
	got := w.String()
	assert.True(t, strings.HasSuffix(got, "tail"))
	assert.LessOrEqual(t, len(got), commandStderrTail)
	assert.Equal(t, strings.ToValidUTF8(got, ""), got, "trimmed tail must stay valid UTF-8")
}

func TestCommandConnRunStopsOnAnAlreadyCancelledContext(t *testing.T) {
	client, transport := startSessionTestSSHServer(t, nil)
	conn := newCommandConn(client, nil)
	t.Cleanup(func() { _ = conn.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := conn.Run(ctx, "sh -s", nil)
	require.ErrorIs(t, err, context.Canceled)
	commands, _ := transport.snapshot()
	assert.Empty(t, commands)
}

func TestCommandConnRunReturnsTheContextErrorWhenCancelledMidCommand(t *testing.T) {
	// "tmux new-session " is the one command the in-process server keeps
	// open (it echoes stdin back), which is what a hung remote command
	// looks like from here.
	client, _ := startSessionTestSSHServer(t, nil)
	conn := newCommandConn(client, nil)
	t.Cleanup(func() { _ = conn.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := conn.Run(ctx, "tmux new-session -A -s hang", nil)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestCommandConnRunPreservesOutputOnTimeout(t *testing.T) {
	client, _ := startSessionTestSSHServer(t, nil)
	conn := newCommandConn(client, nil)
	t.Cleanup(func() { _ = conn.Close() })
	// Allow SSH setup and echoed stdout to complete on slow coverage/race runners.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := conn.Run(ctx, "tmux new-session -A -s hang", strings.NewReader("installer diagnostic\n"))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, "installer diagnostic\n", string(out))
}

func TestCommandConnRunFailsOnAClosedConnection(t *testing.T) {
	client, _ := startSessionTestSSHServer(t, nil)
	conn := newCommandConn(client, nil)
	require.NoError(t, conn.Close())

	_, err := conn.Run(context.Background(), "sh -s", nil)
	require.Error(t, err)
	var exit *ssh.ExitError
	assert.False(t, errors.As(err, &exit), "a dead connection is not a command failure")
}

func TestCommandConnPing(t *testing.T) {
	client, _ := startSessionTestSSHServer(t, nil)
	conn := newCommandConn(client, nil)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.Ping(context.Background()), "any reply to the keepalive means the connection is up")

	// A closed connection either fails the request outright or never
	// answers it; production always pings with a deadline, and so does this.
	require.NoError(t, conn.Close())
	closedCtx, closedCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer closedCancel()
	assert.Error(t, conn.Ping(closedCtx))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledConn := newCommandConn(client, nil)
	t.Cleanup(func() { _ = canceledConn.Close() })
	assert.ErrorIs(t, canceledConn.Ping(ctx), context.Canceled)
}

func TestCommandConnInspectGitContext(t *testing.T) {
	client, _ := startSessionTestSSHServer(t, func(command string) testSSHResponse {
		if strings.HasPrefix(command, "cd '/remote/home/demo/app' && root=") {
			return testSSHResponse{stdout: "/remote/home/demo/app\n/remote/home/demo/app/.git\nmain\n" +
				"git@example.test:demo/app.git\n"}
		}
		return testSSHResponse{
			stdout: "__PANEMUX_GIT_CONTEXT_ERROR__\nshow-toplevel\nfatal: not a git repository\n",
			status: 128,
		}
	})
	conn := newCommandConn(client, nil)
	t.Cleanup(func() { _ = conn.Close() })

	gitCtx, err := conn.InspectGitContext(context.Background(), "/remote/home/demo/app")
	require.NoError(t, err)
	assert.Equal(t, GitContext{
		Root: "/remote/home/demo/app", CommonDir: "/remote/home/demo/app/.git", Branch: "main",
		OriginURL: "git@example.test:demo/app.git", Repo: "app",
	}, gitCtx)

	_, err = conn.InspectGitContext(context.Background(), "/remote/home/demo/plain")
	var gitErr *GitContextError
	require.ErrorAs(t, err, &gitErr)
	assert.Equal(t, GitContextCauseNotGitRepo, gitErr.Cause)

	_, err = conn.InspectGitContext(context.Background(), "relative/path")
	require.ErrorAs(t, err, &gitErr)
	assert.Equal(t, GitContextCauseInvalidCWD, gitErr.Cause)
}

func startCommandConnDialTestServer(t *testing.T, signer ssh.Signer) SSHConfig {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	serverCfg := &ssh.ServerConfig{NoClientAuth: true}
	serverCfg.AddHostKey(signer)
	transport := &testSSHTransport{}
	go func() {
		for {
			raw, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go transport.serve(raw, serverCfg)
		}
	}()

	addr := listener.Addr().(*net.TCPAddr)
	knownHostsPath := filepath.Join(t.TempDir(), "known_hosts")
	knownHostsLine := knownhosts.Line(
		[]string{fmt.Sprintf("[%s]:%d", addr.IP.String(), addr.Port)}, signer.PublicKey()) + "\n"
	require.NoError(t, os.WriteFile(knownHostsPath, []byte(knownHostsLine), 0o600))
	return SSHConfig{
		Host: addr.IP.String(), Port: addr.Port, User: "demo", Password: "test-password",
		KnownHostsFile: knownHostsPath,
	}
}

func TestDialCommandConnEndpointIdentityUsesVerifiedHostKeyAndUser(t *testing.T) {
	signer := testSSHSigner(t)
	conn, err := DialCommandConn(startCommandConnDialTestServer(t, signer))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	assert.Equal(t, "sshkey:demo@"+ssh.FingerprintSHA256(signer.PublicKey()), conn.EndpointIdentity())
}

func TestDialCommandConnDoesNotIdentifyAnUnverifiedHostKey(t *testing.T) {
	serverSigner := testSSHSigner(t)
	cfg := startCommandConnDialTestServer(t, serverSigner)
	otherSigner := testSSHSigner(t)
	addr := fmt.Sprintf("[%s]:%d", cfg.Host, cfg.Port)
	knownHostsLine := knownhosts.Line([]string{addr}, otherSigner.PublicKey()) + "\n"
	require.NoError(t, os.WriteFile(cfg.KnownHostsFile, []byte(knownHostsLine), 0o600))

	_, err := DialCommandConn(cfg)
	require.Error(t, err, "a host key rejected by known_hosts must never become an endpoint identity")
}

func TestDialCommandConnEndpointIdentityChangesWithHostKeyOrUser(t *testing.T) {
	firstSigner := testSSHSigner(t)
	first, err := DialCommandConn(startCommandConnDialTestServer(t, firstSigner))
	require.NoError(t, err)
	t.Cleanup(func() { _ = first.Close() })

	secondSigner := testSSHSigner(t)
	second, err := DialCommandConn(startCommandConnDialTestServer(t, secondSigner))
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })

	otherUserConfig := startCommandConnDialTestServer(t, firstSigner)
	otherUserConfig.User = "other"
	otherUser, err := DialCommandConn(otherUserConfig)
	require.NoError(t, err)
	t.Cleanup(func() { _ = otherUser.Close() })

	assert.NotEqual(t, first.EndpointIdentity(), second.EndpointIdentity(),
		"a replacement host key is a replacement endpoint")
	assert.NotEqual(t, first.EndpointIdentity(), otherUser.EndpointIdentity(),
		"a different login user owns a different agmsg store")
}

func TestDialCommandConnReportsADialFailure(t *testing.T) {
	_, err := DialCommandConn(SSHConfig{Host: "example.invalid", KeyFile: "relative/key"})
	require.Error(t, err)
}

// A shared connection must permit collection and relay to overlap, and cancel
// only the exec channel that owns the canceled context.
//
//efficacy:exempt existing CommandConn concurrency is unchanged; compatibility coverage for the shared transport
func TestCommandConnConcurrentExecCancellationIsIsolated(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	client, _ := startSessionTestSSHServer(t, func(command string) testSSHResponse {
		if command == "slow" {
			close(started)
			<-release
		}
		return testSSHResponse{stdout: command}
	})
	defer close(release)
	conn := newCommandConn(client, nil)
	t.Cleanup(func() { _ = conn.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := conn.Run(ctx, "slow", nil); done <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("slow exec did not start")
	}
	bounded, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	out, err := conn.Run(bounded, "parallel", nil)
	require.NoError(t, err)
	assert.Equal(t, "parallel", string(out))
	cancel()
	select {
	case canceledErr := <-done:
		require.ErrorIs(t, canceledErr, context.Canceled)
	case <-bounded.Done():
		t.Fatal("canceled exec did not stop")
	}
	require.NoError(t, conn.Ping(bounded))
	out, err = conn.Run(bounded, "after-cancel", nil)
	require.NoError(t, err)
	assert.Equal(t, "after-cancel", string(out))
}

func TestCommandConnLimitsConcurrentExecSessionsAndRespectsContext(t *testing.T) {
	var inFlight, maxSeen atomic.Int32
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	client, _ := startSessionTestSSHServer(t, func(command string) testSSHResponse {
		cur := inFlight.Add(1)
		for {
			prev := maxSeen.Load()
			if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
				break
			}
		}
		if command == "hold" {
			entered <- struct{}{}
			<-release
		}
		inFlight.Add(-1)
		return testSSHResponse{stdout: command}
	})
	conn := newCommandConnWithLimits(client, nil, 2, 0, 0, "")
	t.Cleanup(func() { _ = conn.Close() })

	done := make(chan error, 2)
	for range 2 {
		go func() { _, err := conn.Run(context.Background(), "hold", nil); done <- err }()
	}
	<-entered
	<-entered

	waitCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err := conn.Run(waitCtx, "queued", nil)
	require.ErrorIs(t, err, context.DeadlineExceeded, "caller waiting for a session slot must honor ctx")
	assert.Equal(t, int32(2), maxSeen.Load(), "in-flight exec channels must not exceed maxSessions")

	close(release)
	for range 2 {
		require.NoError(t, <-done)
	}
}

func TestCommandConnKeepaliveClosesDeadConnection(t *testing.T) {
	client, transport := startSessionTestSSHServer(t, nil)
	conn := newCommandConnWithLimits(client, nil, commandMaxSessions, 20*time.Millisecond, 20*time.Millisecond, "")
	t.Cleanup(func() { _ = conn.Close() })

	// Drop the underlying transport so the periodic keepalive fails and closes
	// the CommandConn proactively instead of waiting for a caller timeout.
	transport.closeConnections()
	select {
	case <-conn.keepaliveCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("keepaliveLoop did not proactively close CommandConn after transport drop")
	}

	_, err := conn.Run(context.Background(), "echo after-close", nil)
	require.ErrorContains(t, err, "closed")
}

func TestBoundedSSHRunnerTimesOutOnStalledExec(t *testing.T) {
	client, _ := startSessionTestSSHServer(t, nil)
	runner := boundedSSHRunner{client: client, timeout: 60 * time.Millisecond}

	start := time.Now()
	_, err := runner.Output("tmux new-session -A -s stalled")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), time.Second, "stalled auxiliary exec must not hang indefinitely")
}

func TestRunSSHClientOutputTimesOutWhenNewSessionStalls(t *testing.T) {
	// A half-open SSH link drops SSH_MSG_CHANNEL_OPEN_CONFIRMATION so
	// client.NewSession() itself blocks indefinitely unless guarded by ctx.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	stop := make(chan struct{})
	t.Cleanup(func() {
		close(stop)
		_ = ln.Close()
	})
	serverCfg := &ssh.ServerConfig{NoClientAuth: true}
	serverCfg.AddHostKey(testSSHSigner(t))
	go func() {
		raw, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer raw.Close()
		srv, chans, reqs, srvErr := ssh.NewServerConn(raw, serverCfg)
		if srvErr != nil {
			return
		}
		defer srv.Close()
		go ssh.DiscardRequests(reqs)
		// Deliberately never accept or reject incoming NewChannel requests to
		// simulate a packet blackhole on channel open.
		for {
			select {
			case _, ok := <-chans:
				if !ok {
					return
				}
				<-stop
				return
			case <-stop:
				return
			}
		}
	}()

	client, err := ssh.Dial("tcp", ln.Addr().String(), &ssh.ClientConfig{
		User:            "test",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // test loopback listener
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = runSSHClientOutput(ctx, client, "echo never", nil)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), time.Second, "stalled NewSession must respect ctx timeout")
}
