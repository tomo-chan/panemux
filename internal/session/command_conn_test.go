package session

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestCommandConnRunReturnsStdoutOverARealExecChannel(t *testing.T) {
	client, transport := startSessionTestSSHServer(t, func(command string) testSSHResponse {
		if command == "sh -s" {
			return testSSHResponse{stdout: "collected\n"}
		}
		return testSSHResponse{stderr: "unexpected command", status: 1}
	})
	conn := newCommandConn(client, nil)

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

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := conn.Run(ctx, "tmux new-session -A -s hang", nil)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestCommandConnRunPreservesOutputOnTimeout(t *testing.T) {
	client, _ := startSessionTestSSHServer(t, nil)
	conn := newCommandConn(client, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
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
	require.NoError(t, conn.Ping(context.Background()), "any reply to the keepalive means the connection is up")

	// A closed connection either fails the request outright or never
	// answers it; production always pings with a deadline, and so does this.
	require.NoError(t, conn.Close())
	closedCtx, closedCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer closedCancel()
	assert.Error(t, conn.Ping(closedCtx))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, newCommandConn(client, nil).Ping(ctx), context.Canceled)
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
