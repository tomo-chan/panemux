package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
)

const (
	// commandMaxSessions bounds concurrent exec channels per CommandConn below
	// OpenSSH's default MaxSessions (10) so concurrent collection, Git lookups,
	// relay polls, and tool checks cannot trigger channel-open rejections or
	// cascade connection drops (issue #538).
	commandMaxSessions = 6

	commandKeepaliveInterval = 15 * time.Second
	commandKeepaliveTimeout  = 5 * time.Second

	// sshExecTimeout bounds auxiliary SSH exec commands on pane and utility
	// connections (CWD, workdir inspection, Git context, agent detection, shell
	// and directory listing) so a half-open SSH link cannot hang an HTTP handler
	// or exhaust browser connection slots (issue #538).
	sshExecTimeout = 5 * time.Second
)

// CommandConn is an SSH connection kept open to run short, non-interactive
// commands, one exec channel each. The shared host executor holds one per
// ssh_connections entry and reuses it across task observation, messaging, and host tools;
// it is never shared with a pane, which keeps its own connection.
type CommandConn struct {
	client           *ssh.Client
	jumpClient       *ssh.Client // non-nil when connected via ProxyJump; closed after client
	sem              chan struct{}
	keepaliveCtx     context.Context
	stopKeepalive    context.CancelFunc
	closeOnce        sync.Once
	endpointIdentity string
}

// DialUnix opens only an SSH direct-streamlocal channel on the shared command
// connection. RPC callers must enforce their own application response deadline.
func (c *CommandConn) DialUnix(ctx context.Context, path string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type result struct {
		conn net.Conn
		err  error
	}
	done := make(chan result, 1)
	go func() { conn, err := c.client.Dial("unix", path); done <- result{conn, err} }()
	select {
	case got := <-done:
		return got.conn, got.err
	case <-ctx.Done():
		// An unconfirmed channel has no handle to close. Retire the command
		// transport so a peer answering keepalives cannot leak pending opens.
		go func() { _ = c.Close() }()
		go func() {
			got := <-done
			if got.conn != nil {
				_ = got.conn.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// DialCommandConn connects with the same dialer panes use, so ProxyJump,
// ProxyCommand and known_hosts verification behave identically.
func DialCommandConn(cfg SSHConfig) (*CommandConn, error) {
	var hostKey ssh.PublicKey
	client, jumpClient, err := dialSSHClientObserved(cfg, func(key ssh.PublicKey) { hostKey = key })
	if err != nil {
		return nil, err
	}
	return newCommandConnWithIdentity(client, jumpClient, sshEndpointIdentity(cfg.User, hostKey)), nil
}

// sshEndpointIdentity is the stable destination identity relay cursors use:
// the verified target host key, not the alias, network route, or credentials
// that happened to reach it, plus the login user whose agmsg store the
// connection reads. It intentionally omits hostname and port: moving DNS or
// listening sockets does not move that user's store, while rotating the host
// key does represent a replacement endpoint for relay purposes.
func sshEndpointIdentity(user string, hostKey ssh.PublicKey) string {
	return "sshkey:" + user + "@" + ssh.FingerprintSHA256(hostKey)
}

// EndpointIdentity returns the identity confirmed during this connection's
// SSH handshake. Test constructors that bypass the dial path return empty.
func (c *CommandConn) EndpointIdentity() string { return c.endpointIdentity }

func newCommandConn(client, jumpClient *ssh.Client) *CommandConn {
	return newCommandConnWithIdentity(client, jumpClient, "")
}

func newCommandConnWithIdentity(client, jumpClient *ssh.Client, endpointIdentity string) *CommandConn {
	return newCommandConnWithLimits(
		client, jumpClient, commandMaxSessions, commandKeepaliveInterval, commandKeepaliveTimeout, endpointIdentity,
	)
}

func newCommandConnWithLimits(
	client, jumpClient *ssh.Client,
	maxSessions int,
	keepaliveInterval, keepaliveTimeout time.Duration,
	endpointIdentity string,
) *CommandConn {
	keepaliveCtx, stopKeepalive := context.WithCancel(context.Background())
	c := &CommandConn{
		client:           client,
		jumpClient:       jumpClient,
		sem:              make(chan struct{}, maxSessions),
		keepaliveCtx:     keepaliveCtx,
		stopKeepalive:    stopKeepalive,
		endpointIdentity: endpointIdentity,
	}
	if keepaliveInterval > 0 {
		go c.keepaliveLoop(keepaliveInterval, keepaliveTimeout)
	}
	return c
}

func (c *CommandConn) keepaliveLoop(interval, timeout time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-c.keepaliveCtx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(c.keepaliveCtx, timeout)
			err := c.Ping(ctx)
			cancel()
			if err != nil {
				_ = c.Close()
				return
			}
		}
	}
}

// Run runs cmd in a new exec channel with stdin as its input and returns its
// standard output. A command that exits non-zero returns an error wrapping
// *ssh.ExitError, whose ExitStatus method tells it apart from a failed
// connection; the tail of its stderr is appended to that error and never to
// the output. Canceling ctx closes the channel, preserving any stdout captured
// before cancellation.
func (c *CommandConn) Run(ctx context.Context, cmd string, stdin io.Reader) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.keepaliveCtx.Err() != nil {
		return nil, errors.New("ssh command connection closed")
	}
	select {
	case <-c.keepaliveCtx.Done():
		return nil, errors.New("ssh command connection closed")
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return runSSHClientOutput(ctx, c.client, cmd, stdin)
}

// openSSHSessionWithContext opens a new SSH session while respecting ctx so a
// half-open TCP link (blocking SSH_MSG_CHANNEL_OPEN_CONFIRMATION) cannot hang
// callers indefinitely.
func openSSHSessionWithContext(ctx context.Context, client *ssh.Client) (*ssh.Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type result struct {
		sess *ssh.Session
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		sess, err := client.NewSession()
		ch <- result{sess: sess, err: err}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			return nil, fmt.Errorf("new ssh session: %w", res.err)
		}
		return res.sess, nil
	case <-ctx.Done():
		go func() {
			if res := <-ch; res.sess != nil {
				_ = res.sess.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

// runSSHClientOutput runs cmd on client in a new exec channel bounded by ctx.
// Canceling ctx aborts session open or closes the channel so a half-open SSH
// link cannot hang callers.
func runSSHClientOutput(ctx context.Context, client *ssh.Client, cmd string, stdin io.Reader) ([]byte, error) {
	sess, err := openSSHSessionWithContext(ctx, client)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	sess.Stdin = stdin

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.Close()
		case <-done:
		}
	}()

	var stderr tailWriter
	sess.Stderr = &stderr
	out, err := sess.Output(cmd)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return out, ctxErr
		}
		if tail := stderr.String(); tail != "" {
			return out, fmt.Errorf("%w: %s", err, tail)
		}
		return out, err
	}
	return out, nil
}

// boundedSSHRunner runs each auxiliary exec on a pane or utility ssh.Client
// with sshExecTimeout so stalled SSH connections fail fast instead of hanging
// HTTP handlers indefinitely.
type boundedSSHRunner struct {
	client  *ssh.Client
	timeout time.Duration
}

func newBoundedSSHRunner(client *ssh.Client) sshSessionRunner {
	return boundedSSHRunner{client: client, timeout: sshExecTimeout}
}

func (r boundedSSHRunner) Output(cmd string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), r.timeout)
	defer cancel()
	return runSSHClientOutput(ctx, r.client, cmd, nil)
}

func (r boundedSSHRunner) Close() error { return nil }

// commandStderrTail bounds the stderr a failed command reports: enough for a
// shell's last diagnostics, never a chatty command's whole log.
const commandStderrTail = 2048

// tailWriter keeps the last commandStderrTail bytes written to it.
type tailWriter struct{ buf []byte }

func (w *tailWriter) Write(p []byte) (int, error) {
	//mutation:exempt[CONDITIONALS_BOUNDARY] EQUIVALENT: exact-tail writes produce the same buffer via either branch
	if len(p) >= commandStderrTail {
		w.buf = append(w.buf[:0], p[len(p)-commandStderrTail:]...)
		return len(p), nil
	}
	w.buf = append(w.buf, p...)
	//mutation:exempt[CONDITIONALS_BOUNDARY] EQUIVALENT: extra == 0 copies buf[0:] onto buf[:0], a no-op
	if extra := len(w.buf) - commandStderrTail; extra > 0 {
		w.buf = append(w.buf[:0], w.buf[extra:]...)
	}
	return len(p), nil
}

func (w *tailWriter) String() string {
	b := w.buf
	for len(b) > 0 && !utf8.RuneStart(b[0]) {
		b = b[1:]
	}
	return strings.TrimSpace(string(b))
}

// Ping reports whether the connection still answers: it sends an OpenSSH
// keepalive request and waits for any reply. A server that does not know the
// request still replies (with a refusal), so only a dead or stalled
// connection makes Ping fail.
func (c *CommandConn) Ping(ctx context.Context) error {
	return pingSSH(ctx, c.client)
}

// pingSSH sends client an OpenSSH keepalive request and waits for any reply,
// or for ctx to end.
func pingSSH(ctx context.Context, client *ssh.Client) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	replied := make(chan error, 1)
	go func() {
		_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
		replied <- err
	}()
	select {
	case err := <-replied:
		if err != nil {
			return fmt.Errorf("ssh keepalive: %w", err)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// InspectGitContext resolves Git metadata for cwd on the remote host, with
// the same command and the same cwd validation an ssh pane's header uses.
func (c *CommandConn) InspectGitContext(ctx context.Context, cwd string) (GitContext, error) {
	return remoteGitContext(commandConnRunner{ctx: ctx, conn: c}, cwd)
}

// Close stops background keepalives and closes the connection and, after it,
// any ProxyJump connection.
func (c *CommandConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.stopKeepalive()
		err = c.client.Close()
		if c.jumpClient != nil {
			_ = c.jumpClient.Close()
		}
	})
	return err
}

// commandConnRunner adapts CommandConn to sshSessionRunner, the shape
// remoteGitContext takes.
type commandConnRunner struct {
	ctx  context.Context
	conn *CommandConn
}

func (r commandConnRunner) Output(cmd string) ([]byte, error) {
	return r.conn.Run(r.ctx, cmd, nil)
}

func (r commandConnRunner) Close() error { return nil }
