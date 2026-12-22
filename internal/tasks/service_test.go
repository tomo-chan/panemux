package tasks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/homedir"
	"panemux/internal/hostexec"
	"panemux/internal/session"

	"panemux/internal/testcap"
)

// minimalOutput is a complete collection with one busy claude session.
func minimalOutput(sessionID string) []byte {
	return fullOutput(
		"::panemux-tasks v2",
		"::now 1000",
		"::section claude/state",
		"::file 7.json",
		`{"pid":7,"sessionId":"`+sessionID+`","status":"busy","statusUpdatedAt":999000}`,
		"::section ps",
		"7 1 claude",
		"::section tmux",
		"::section cwd",
		"::section claude/transcripts",
		"::end",
	)
}

type exitStatusError struct{ status int }

func (e exitStatusError) Error() string   { return "exit " + strconv.Itoa(e.status) }
func (e exitStatusError) ExitStatus() int { return e.status }

type fakeConn struct {
	runErr  error
	gitErr  error
	pingErr error
	// hangOn makes Run block, as hang below does, for that script only.
	hangOn      string
	probeOutput []byte
	output      []byte
	cmds        []string
	stdins      []string
	gitCWDs     []string
	closed      int
	pings       int
	mu          sync.Mutex
	// hang makes Run block until its context ends, like a script that
	// outlasts the collection's time budget on a healthy connection.
	hang bool
}

func (c *fakeConn) Run(ctx context.Context, cmd string, stdin io.Reader) ([]byte, error) {
	if c.hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	var data []byte
	if stdin != nil {
		data, _ = io.ReadAll(stdin)
	}
	if c.hangOn != "" && string(data) == c.hangOn {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cmds = append(c.cmds, cmd)
	if stdin != nil {
		c.stdins = append(c.stdins, string(data))
	}
	if string(data) == probeScript && c.probeOutput != nil {
		return c.probeOutput, c.runErr
	}
	return c.output, c.runErr
}

func (c *fakeConn) InspectGitContext(_ context.Context, cwd string) (session.GitContext, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gitCWDs = append(c.gitCWDs, cwd)
	return session.GitContext{Branch: "main", Root: cwd}, c.gitErr
}

func (c *fakeConn) Ping(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pings++
	return c.pingErr
}

func (c *fakeConn) pingCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pings
}

func (c *fakeConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed++
	return nil
}

func (c *fakeConn) closeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// closeReleasedProbeConn keeps a probe open until the connection itself is
// closed, as a half-open SSH exec channel can when cancellation does not
// reach the remote command.
type closeReleasedProbeConn struct {
	probeStarted chan struct{}
	closed       chan struct{}
	output       []byte
	closeOnce    sync.Once
}

func newCloseReleasedProbeConn(output []byte) *closeReleasedProbeConn {
	return &closeReleasedProbeConn{
		output:       output,
		probeStarted: make(chan struct{}, 1),
		closed:       make(chan struct{}),
	}
}

func (c *closeReleasedProbeConn) Run(_ context.Context, _ string, stdin io.Reader) ([]byte, error) {
	data, _ := io.ReadAll(stdin)
	if string(data) == probeScript {
		select {
		case c.probeStarted <- struct{}{}:
		default:
		}
		<-c.closed
		return nil, errors.New("connection closed")
	}
	return c.output, nil
}

func (c *closeReleasedProbeConn) InspectGitContext(context.Context, string) (session.GitContext, error) {
	return session.GitContext{}, nil
}

func (c *closeReleasedProbeConn) Ping(context.Context) error { return nil }

func (c *closeReleasedProbeConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

type fakeDialer struct {
	gate  chan struct{}
	conns []*fakeConn
	errs  []error
	calls int
	mu    sync.Mutex
}

func (d *fakeDialer) dial(string) (Conn, error) {
	if d.gate != nil {
		<-d.gate
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	i := d.calls
	d.calls++
	if i < len(d.errs) && d.errs[i] != nil {
		return nil, d.errs[i]
	}
	return d.conns[i], nil
}

func (d *fakeDialer) callCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

type clock struct {
	now time.Time
	mu  sync.Mutex
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func localOutput(out []byte, err error) func(context.Context, string) ([]byte, error) {
	return func(context.Context, string) ([]byte, error) { return out, err }
}

func hostResult(t *testing.T, snap Snapshot, name string) HostResult {
	t.Helper()
	for _, h := range snap.Hosts {
		if h.Name == name {
			return h
		}
	}
	require.Failf(t, "host not found", "%q", name)
	return HostResult{}
}

func TestCollect_LocalHostOnly(t *testing.T) {
	clk := &clock{now: collectedAt}
	svc := New(Options{RunLocal: localOutput(minimalOutput("local-sess"), nil), Now: clk.Now})
	defer svc.Close()

	snap := svc.Collect(context.Background())
	require.Len(t, snap.Hosts, 1)
	assert.Equal(t, HostResult{Name: "", Status: HostOK, CollectedAt: &collectedAt,
		BoardAgents: []BoardAgent{{Agent: "claude", PID: 7, Location: Location{Kind: LocationOutside}}}}, snap.Hosts[0])
	require.Len(t, snap.Tasks, 1)
	assert.Equal(t, "local:claude:local-sess", snap.Tasks[0].ID)
	assert.Equal(t, collectedAt.Add(-time.Second), *snap.Tasks[0].StatusSince)
}

func TestCollect_HostsAreSortedAfterLocalAndFailuresStayPerHost(t *testing.T) {
	good := &fakeConn{output: minimalOutput("remote-sess")}
	dialer := &fakeDialer{conns: []*fakeConn{good}}
	svc := New(Options{
		Hosts:    func() []string { return []string{"zeta", "", "alpha"} },
		Dial:     func(name string) (Conn, error) { return dialByName(name, dialer) },
		RunLocal: localOutput(nil, errors.New("sh: not found")),
		Now:      (&clock{now: collectedAt}).Now,
	})
	defer svc.Close()

	snap := svc.Collect(context.Background())
	names := []string{}
	for _, h := range snap.Hosts {
		names = append(names, h.Name)
	}
	assert.Equal(t, []string{"", "alpha", "zeta"}, names, "the empty name from config is not a second local host")

	local := hostResult(t, snap, "")
	assert.Equal(t, HostError, local.Status)
	assert.Contains(t, local.Error, "sh: not found")
	assert.Nil(t, local.CollectedAt)

	assert.Equal(t, HostOK, hostResult(t, snap, "alpha").Status)
	zeta := hostResult(t, snap, "zeta")
	assert.Equal(t, HostError, zeta.Status)
	assert.Contains(t, zeta.Error, "no route")

	require.Len(t, snap.Tasks, 1)
	assert.Equal(t, "ssh:alpha:claude:remote-sess", snap.Tasks[0].ID)
	assert.Equal(t, "alpha", snap.Tasks[0].Host)
}

func dialByName(name string, dialer *fakeDialer) (Conn, error) {
	if name == "zeta" {
		return nil, errors.New("no route to host")
	}
	return dialer.dial(name)
}

func TestCollect_ReusesOneConnectionAndSendsTheScriptOnStdin(t *testing.T) {
	conn := &fakeConn{output: minimalOutput("s")}
	dialer := &fakeDialer{conns: []*fakeConn{conn}}
	svc := New(Options{
		Hosts:    func() []string { return []string{"build-box"} },
		Dial:     dialer.dial,
		RunLocal: localOutput(minimalOutput("l"), nil),
	})
	defer svc.Close()

	collectAndProbe(svc)
	collectAndProbe(svc)

	assert.Equal(t, 1, dialer.callCount())
	assert.Equal(t, []string{"sh -s", "sh -s", "sh -s"}, conn.cmds)
	assert.Equal(t, []string{collectScript, probeScript, collectScript}, conn.stdins,
		"the probe runs once, after the first collection")
	assert.Zero(t, conn.closeCount())
}

func TestCollect_ATransportFailureDropsTheConnectionAndRedialsAtOnce(t *testing.T) {
	broken := &fakeConn{runErr: errors.New("EOF")}
	fresh := &fakeConn{output: minimalOutput("s")}
	dialer := &fakeDialer{conns: []*fakeConn{broken, fresh}}
	svc := New(Options{
		Hosts:    func() []string { return []string{"build-box"} },
		Dial:     dialer.dial,
		RunLocal: localOutput(minimalOutput("l"), nil),
	})
	defer svc.Close()

	first := svc.Collect(context.Background())
	assert.Equal(t, HostError, hostResult(t, first, "build-box").Status)
	assert.Contains(t, hostResult(t, first, "build-box").Error, "EOF")
	assert.Equal(t, 1, broken.closeCount())

	second := svc.Collect(context.Background())
	assert.Equal(t, HostOK, hostResult(t, second, "build-box").Status)
	assert.Equal(t, 2, dialer.callCount())
}

// A script that outlasts the time budget on a connection that still answers
// keeps the connection: dropping it would redial every collection and never
// produce a result.
func TestCollect_ATimedOutScriptOnAHealthyConnectionKeepsIt(t *testing.T) {
	conn := &fakeConn{hang: true}
	dialer := &fakeDialer{conns: []*fakeConn{conn}}
	svc := New(Options{
		Hosts:       func() []string { return []string{"slow"} },
		Dial:        dialer.dial,
		RunLocal:    localOutput(minimalOutput("l"), nil),
		HostTimeout: 30 * time.Millisecond,
	})
	defer svc.Close()

	first := hostResult(t, svc.Collect(context.Background()), "slow")
	assert.Equal(t, HostError, first.Status)
	assert.Equal(t, "task collection on slow did not finish within 30ms", first.Error)
	svc.Collect(context.Background())

	assert.Equal(t, 1, dialer.callCount())
	assert.Zero(t, conn.closeCount())
	assert.Equal(t, 2, conn.pingCount())
}

func TestCollect_ATimedOutScriptOnADeadConnectionDropsIt(t *testing.T) {
	dead := &fakeConn{hang: true, pingErr: errors.New("EOF")}
	fresh := &fakeConn{output: minimalOutput("s")}
	dialer := &fakeDialer{conns: []*fakeConn{dead, fresh}}
	svc := New(Options{
		Hosts:       func() []string { return []string{"slow"} },
		Dial:        dialer.dial,
		RunLocal:    localOutput(minimalOutput("l"), nil),
		HostTimeout: 30 * time.Millisecond,
	})
	defer svc.Close()

	first := hostResult(t, svc.Collect(context.Background()), "slow")
	assert.Equal(t, HostError, first.Status)
	assert.Equal(t, 1, dead.closeCount())
	assert.Equal(t, HostOK, hostResult(t, svc.Collect(context.Background()), "slow").Status)
	assert.Equal(t, 2, dialer.callCount())
}

func TestCollect_ACommandFailureKeepsTheConnection(t *testing.T) {
	conn := &fakeConn{runErr: exitStatusError{status: 127}}
	dialer := &fakeDialer{conns: []*fakeConn{conn}}
	svc := New(Options{
		Hosts:    func() []string { return []string{"build-box"} },
		Dial:     dialer.dial,
		RunLocal: localOutput(minimalOutput("l"), nil),
	})
	defer svc.Close()

	snap := svc.Collect(context.Background())
	assert.Equal(t, HostError, hostResult(t, snap, "build-box").Status)
	svc.Collect(context.Background())
	assert.Equal(t, 1, dialer.callCount())
	assert.Zero(t, conn.closeCount())
}

func TestCollect_UnparseableOutputIsAHostError(t *testing.T) {
	conn := &fakeConn{output: []byte("::panemux-tasks v2\n::now 1\n")}
	svc := New(Options{
		Hosts:    func() []string { return []string{"build-box"} },
		Dial:     (&fakeDialer{conns: []*fakeConn{conn}}).dial,
		RunLocal: localOutput(minimalOutput("l"), nil),
	})
	defer svc.Close()

	snap := svc.Collect(context.Background())
	host := hostResult(t, snap, "build-box")
	assert.Equal(t, HostError, host.Status)
	assert.Contains(t, host.Error, "ended early")
}

func TestCollect_AFailedDialWaitsBeforeRetryingUnlessReconnected(t *testing.T) {
	conn := &fakeConn{output: minimalOutput("s")}
	dialer := &fakeDialer{
		conns: []*fakeConn{nil, nil, conn},
		errs:  []error{errors.New("i/o timeout"), errors.New("still down"), nil},
	}
	clk := &clock{now: collectedAt}
	svc := New(Options{
		Hosts:      func() []string { return []string{"gpu-box"} },
		Dial:       dialer.dial,
		RunLocal:   localOutput(minimalOutput("l"), nil),
		Now:        clk.Now,
		RetryAfter: 10 * time.Second,
	})
	defer svc.Close()

	first := hostResult(t, svc.Collect(context.Background()), "gpu-box")
	assert.Equal(t, HostError, first.Status)
	assert.Equal(t, "connect to gpu-box: i/o timeout", first.Error)

	clk.advance(9 * time.Second)
	second := hostResult(t, svc.Collect(context.Background()), "gpu-box")
	assert.Equal(t, first, second, "the remembered failure is reported without dialing")
	assert.Equal(t, 1, dialer.callCount())

	clk.advance(time.Second) // exactly RetryAfter since the failure
	third := hostResult(t, svc.Collect(context.Background()), "gpu-box")
	assert.Equal(t, "connect to gpu-box: still down", third.Error)
	assert.Equal(t, 2, dialer.callCount())

	require.NoError(t, svc.Reconnect("gpu-box"))
	fourth := hostResult(t, svc.Collect(context.Background()), "gpu-box")
	assert.Equal(t, HostOK, fourth.Status)
	assert.Equal(t, 3, dialer.callCount())
}

func TestCollect_RetryAfterDefaultsToAMinute(t *testing.T) {
	dialer := &fakeDialer{errs: []error{errors.New("down"), errors.New("down")}, conns: []*fakeConn{nil, nil}}
	clk := &clock{now: collectedAt}
	svc := New(Options{
		Hosts:    func() []string { return []string{"gpu-box"} },
		Dial:     dialer.dial,
		RunLocal: localOutput(minimalOutput("l"), nil),
		Now:      clk.Now,
	})
	defer svc.Close()

	svc.Collect(context.Background())
	clk.advance(59 * time.Second)
	svc.Collect(context.Background())
	assert.Equal(t, 1, dialer.callCount())
	clk.advance(time.Second)
	svc.Collect(context.Background())
	assert.Equal(t, 2, dialer.callCount())
}

func TestCollect_ASlowDialReportsConnectingAndServesTheNextCollection(t *testing.T) {
	conn := &fakeConn{output: minimalOutput("s")}
	dialer := &fakeDialer{conns: []*fakeConn{conn}, gate: make(chan struct{})}
	svc := New(Options{
		Hosts:       func() []string { return []string{"slow-box"} },
		Dial:        dialer.dial,
		RunLocal:    localOutput(minimalOutput("l"), nil),
		HostTimeout: 20 * time.Millisecond,
	})
	defer svc.Close()

	first := hostResult(t, svc.Collect(context.Background()), "slow-box")
	assert.Equal(t, HostResult{Name: "slow-box", Status: HostConnecting}, first)

	close(dialer.gate)
	require.Eventually(t, func() bool {
		return hostResult(t, svc.Collect(context.Background()), "slow-box").Status == HostOK
	}, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, 1, dialer.callCount(), "the dial that was in flight is the one reused")
}

func TestCollect_AHostRemovedFromTheConfigIsDisconnected(t *testing.T) {
	conn := &fakeConn{output: minimalOutput("s")}
	hosts := []string{"build-box"}
	var mu sync.Mutex
	svc := New(Options{
		Hosts: func() []string {
			mu.Lock()
			defer mu.Unlock()
			return hosts
		},
		Dial:     (&fakeDialer{conns: []*fakeConn{conn}}).dial,
		RunLocal: localOutput(minimalOutput("l"), nil),
	})
	defer svc.Close()

	svc.Collect(context.Background())
	mu.Lock()
	hosts = nil
	mu.Unlock()
	snap := svc.Collect(context.Background())

	assert.Len(t, snap.Hosts, 1)
	assert.Equal(t, 1, conn.closeCount())
}

func TestReconnect(t *testing.T) {
	conn := &fakeConn{output: minimalOutput("s")}
	svc := New(Options{
		Hosts:    func() []string { return []string{"build-box"} },
		Dial:     (&fakeDialer{conns: []*fakeConn{conn, conn}}).dial,
		RunLocal: localOutput(minimalOutput("l"), nil),
	})
	defer svc.Close()

	err := svc.Reconnect("nope")
	require.ErrorIs(t, err, ErrUnknownHost)
	require.NoError(t, svc.Reconnect("build-box"), "a host never connected can still be reconnected")

	svc.Collect(context.Background())
	require.NoError(t, svc.Reconnect("build-box"))
	assert.Equal(t, 1, conn.closeCount())
}

func TestClose_ClosingTheOwnedPoolReleasesAProbeThatIgnoresCancellation(t *testing.T) {
	conn := newCloseReleasedProbeConn(minimalOutput("s"))
	svc := New(Options{
		Hosts:    func() []string { return []string{"build-box"} },
		Dial:     func(string) (Conn, error) { return conn, nil },
		RunLocal: localOutput(minimalOutput("l"), nil),
	})

	snap := svc.Collect(context.Background())
	require.Equal(t, HostOK, hostResult(t, snap, "build-box").Status)
	select {
	case <-conn.probeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("probe did not start")
	}

	closed := make(chan struct{})
	go func() {
		svc.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not return with a probe waiting for the connection to close")
	}
}

func TestClose_LeavesAnInjectedExecutionPoolOpen(t *testing.T) {
	conn := &fakeConn{output: minimalOutput("s")}
	dialer := &fakeDialer{conns: []*fakeConn{conn}}
	hosts := func() []string { return []string{"build-box"} }
	runLocalOutput := localOutput(minimalOutput("l"), nil)
	pool := hostexec.New(hostexec.Options{Hosts: hosts, Dial: dialer.dial, RunLocal: runLocalOutput})
	defer pool.Close()
	observer := hostlink.New(hostlink.Options{
		Registrations: agent.Registrations(),
		Execution:     pool,
	})
	svc := New(Options{
		Execution: pool,
		Observer:  observer,
		Hosts:     hosts,
		Dial:      dialer.dial,
		RunLocal:  runLocalOutput,
	})

	snap := svc.Collect(context.Background())
	require.Equal(t, HostOK, hostResult(t, snap, "build-box").Status)
	svc.Close()

	assert.Zero(t, conn.closeCount())
	assert.Equal(t, conn, pool.Current("build-box"))
}

func TestClose_ClosesOpenAndInFlightConnections(t *testing.T) {
	open := &fakeConn{output: minimalOutput("s")}
	late := &fakeConn{output: minimalOutput("t")}
	lateDialer := &fakeDialer{conns: []*fakeConn{late}, gate: make(chan struct{})}
	svc := New(Options{
		Hosts: func() []string { return []string{"fast", "late"} },
		Dial: func(name string) (Conn, error) {
			if name == "fast" {
				return open, nil
			}
			return lateDialer.dial(name)
		},
		RunLocal:    localOutput(minimalOutput("l"), nil),
		HostTimeout: 20 * time.Millisecond,
	})

	snap := svc.Collect(context.Background())
	assert.Equal(t, HostConnecting, hostResult(t, snap, "late").Status)

	svc.Close()
	assert.Equal(t, 1, open.closeCount())

	close(lateDialer.gate)
	require.Eventually(t, func() bool { return late.closeCount() == 1 }, 2*time.Second, 5*time.Millisecond)

	after := svc.Collect(context.Background())
	assert.Equal(t, HostError, hostResult(t, after, "fast").Status)
	assert.Contains(t, hostResult(t, after, "fast").Error, "closed")
}

// A collection waiting on a dial when the service closes gives up on that
// host rather than handing back a connection nobody will close.
func TestCollect_ADialThatFinishesAfterCloseReportsConnecting(t *testing.T) {
	late := &fakeConn{output: minimalOutput("s")}
	started := make(chan struct{})
	dialer := &fakeDialer{conns: []*fakeConn{late}, gate: make(chan struct{})}
	svc := New(Options{
		Hosts:       func() []string { return []string{"late"} },
		Dial:        func(name string) (Conn, error) { close(started); return dialer.dial(name) },
		RunLocal:    localOutput(minimalOutput("l"), nil),
		HostTimeout: 5 * time.Second,
	})

	done := make(chan Snapshot)
	go func() { done <- svc.Collect(context.Background()) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("dial did not start")
	}

	svc.Close()
	close(dialer.gate)

	snap := <-done
	assert.Equal(t, HostConnecting, hostResult(t, snap, "late").Status)
	require.Eventually(t, func() bool { return late.closeCount() == 1 }, 2*time.Second, 5*time.Millisecond)
}

func TestInspectGitContext_UsesTheOpenConnectionOnly(t *testing.T) {
	conn := &fakeConn{output: minimalOutput("s")}
	svc := New(Options{
		Hosts:    func() []string { return []string{"build-box"} },
		Dial:     (&fakeDialer{conns: []*fakeConn{conn}}).dial,
		RunLocal: localOutput(minimalOutput("l"), nil),
	})
	defer svc.Close()

	_, err := svc.InspectGitContext(context.Background(), "build-box", "/remote/home/demo/app")
	require.Error(t, err, "no connection yet, and InspectGitContext does not dial")

	svc.Collect(context.Background())
	gitCtx, err := svc.InspectGitContext(context.Background(), "build-box", "/remote/home/demo/app")
	require.NoError(t, err)
	assert.Equal(t, "main", gitCtx.Branch)
	assert.Equal(t, []string{"/remote/home/demo/app"}, conn.gitCWDs)

	conn.gitErr = errors.New("not a git repository")
	_, err = svc.InspectGitContext(context.Background(), "build-box", "/remote/home/demo/app")
	assert.ErrorContains(t, err, "not a git repository")
}

// The script itself, run by the real local runner against a home directory
// the test controls. `ps` is restricted to this test process so unrelated live
// agents on the developer's machine do not slow or time out the run (issue #408).
//
//efficacy:exempt isolates ps probe to self PID (issue #408); collect parsing predates branch
func TestRunLocal_CollectScriptRunsUnderShAndParses(t *testing.T) {
	testcap.RequirePS(t)
	home := t.TempDir()
	homedir.SetForTest(t, home)

	sessions := filepath.Join(home, ".claude", "sessions")
	require.NoError(t, os.MkdirAll(sessions, 0o700))
	selfPID := os.Getpid()
	isolateHostProcessesToPIDs(t, selfPID)
	require.NoError(t, os.WriteFile(filepath.Join(sessions, strconv.Itoa(selfPID)+".json"),
		[]byte(`{"pid":`+strconv.Itoa(selfPID)+`,"sessionId":"abc","status":"idle"}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(sessions, "ignored.key"), []byte("x"), 0o600))

	project := filepath.Join(home, ".claude", "projects", "-workspace-user-project")
	require.NoError(t, os.MkdirAll(filepath.Join(project, "stopped-one", "subagents"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(project, "stopped-one.jsonl"),
		[]byte(`{"type":"user","cwd":"/workspace/user/project","message":"x"}`+"\n"+`{"cwd":"/second"}`+"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(project, "no-cwd.jsonl"), []byte("{}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(project, "stopped-one", "subagents", "agent-1.jsonl"),
		[]byte(`{"cwd":"/sub"}`+"\n"), 0o600))
	old := filepath.Join(project, "old.jsonl")
	require.NoError(t, os.WriteFile(old, []byte(`{"cwd":"/old"}`+"\n"), 0o600))
	longAgo := time.Now().Add(-10 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(old, longAgo, longAgo))

	out, err := runLocal(context.Background(), collectScript)
	require.NoError(t, err)
	raw, err := parseCollectOutput(out, collectPlan.full)
	require.NoError(t, err)

	assert.InDelta(t, time.Now().Unix(), raw.Now, 5)
	require.Len(t, claudeOf(raw).StateFiles, 1)
	assert.Equal(t, strconv.Itoa(selfPID)+".json", claudeOf(raw).StateFiles[0].Name)

	var sawSelf bool
	for _, p := range raw.Processes {
		sawSelf = sawSelf || p.PID == selfPID
	}
	assert.True(t, sawSelf, "ps lists this test process")

	byID := map[string]transcript{}
	for _, tr := range claudeOf(raw).Transcripts {
		byID[tr.SessionID] = tr
	}
	assert.Len(t, byID, 2, "subagent logs and logs older than 7 days are not listed: %+v", claudeOf(raw).Transcripts)
	assert.Equal(t, "/workspace/user/project", byID["stopped-one"].CWD, "the first cwd in the log")
	assert.Empty(t, byID["no-cwd"].CWD)
	assert.InDelta(t, time.Now().Unix(), byID["stopped-one"].ModTime, 60)
	logBody := `{"type":"user","cwd":"/workspace/user/project","message":"x"}` + "\n" + `{"cwd":"/second"}` + "\n"
	assert.Equal(t, int64(len(logBody)), byID["stopped-one"].Size, "the log's size in bytes")
	assert.Equal(t, int64(3), byID["no-cwd"].Size)
}

// fakeAgentScript writes a shell script named name in dir that sleeps for
// its first argument, and returns its path. ps lists it as
// `/bin/sh <dir>/<name> <seconds>`, the way it lists a real agent run by its
// interpreter (`node .../claude`). A link to sleep is not used: uutils
// coreutils (Ubuntu 26.04) is one binary that refuses to run under another
// name, so such a process exits at once (issue #423).
func fakeAgentScript(t *testing.T, dir, name string) string {
	t.Helper()
	sleepPath, err := exec.LookPath("sleep")
	require.NoError(t, err)
	path := filepath.Join(dir, name)
	script := "#!/bin/sh\n'" + sleepPath + "' \"$1\"\n"
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700)) //nolint:gosec // G306: an executable fixture
	return path
}

// startFakeAgent starts cmd in a process group of its own and stops the
// whole group when the test ends, so the script's sleep goes with it.
func startFakeAgent(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	})
}

// The cwd probe reports a claude process's working directory, and ps lists
// this user's own processes. `claude` here is a script that sleeps.
//
//efficacy:exempt isolates ps probe to fixture PID (issue #408); cwd reading predates branch
func TestRunLocal_ReportsTheWorkingDirectoryOfAClaudeProcess(t *testing.T) {
	testcap.RequirePS(t)
	homedir.SetForTest(t, t.TempDir())
	fake := fakeAgentScript(t, t.TempDir(), "claude")
	workDir := t.TempDir()

	cmd := exec.Command(fake, "30")
	cmd.Dir = workDir
	startFakeAgent(t, cmd)
	isolateHostProcessesToPIDs(t, cmd.Process.Pid)

	out, err := runLocal(context.Background(), collectScript)
	require.NoError(t, err)
	raw, err := parseCollectOutput(out, collectPlan.full)
	require.NoError(t, err)

	var listed bool
	for _, p := range raw.Processes {
		listed = listed || p.PID == cmd.Process.Pid
	}
	assert.True(t, listed, "ps lists the fake claude process")
	if runtime.GOOS == "linux" {
		resolved, err := filepath.EvalSymlinks(workDir)
		require.NoError(t, err)
		assert.Equal(t, resolved, raw.ProcessCWDs[cmd.Process.Pid])
	}
}

// The env probe reports the PANEMUX_PANE_ID a claude or codex process was
// started with, read from its environment and not its command line. Linux
// reads /proc/<pid>/environ. macOS reads `ps -E` instead, which is covered by
// TestRunLocal_ReadsThePaneIDFromPsEOnMacOS: these fake agents are scripts
// run by the OS's own sh, and what macOS shows of an Apple binary's
// environment is nothing (issue #263).
//
//efficacy:exempt isolates ps probe to fixture PIDs (issue #408); Linux env reading predates branch
func TestRunLocal_ReportsThePaneIDInAnAgentsEnvironment(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc/<pid>/environ, which only Linux has")
	}
	homedir.SetForTest(t, t.TempDir())
	binDir := t.TempDir()
	for _, name := range []string{"claude", "codex"} {
		fakeAgentScript(t, binDir, name)
	}

	start := func(name string, env []string, args ...string) int {
		cmd := exec.Command(filepath.Join(binDir, name), args...) //nolint:gosec // G204: fixture binary under test
		cmd.Env = env
		startFakeAgent(t, cmd)
		return cmd.Process.Pid
	}
	withPane := start("claude", []string{"PATH=/usr/bin:/bin", "PANEMUX_PANE_ID=pane-1790346631000-a1b2c"}, "30")
	codex := start("codex", []string{"PANEMUX_PANE_ID=pane-codex"}, "30")
	unsafe := start("claude", []string{"PANEMUX_PANE_ID=my pane"}, "30")
	onlyInArgs := start("claude", []string{"PATH=/usr/bin:/bin"}, "30", "PANEMUX_PANE_ID=pane-argv")
	// Another variable's value can hold a line that looks like the variable
	// itself; only the entry named PANEMUX_PANE_ID counts, wherever it is.
	inAValue := start("claude",
		[]string{"NOTES=line1\nPANEMUX_PANE_ID=pane-other", "PANEMUX_PANE_ID=pane-real"}, "30")
	onlyInAValue := start("claude", []string{"NOTES=line1\nPANEMUX_PANE_ID=pane-other"}, "30")
	withoutPane := start("claude", []string{"PATH=/usr/bin:/bin"}, "30")
	isolateHostProcessesToPIDs(t, withPane, codex, unsafe, onlyInArgs, inAValue, onlyInAValue, withoutPane)

	out, err := runLocal(context.Background(), collectScript)
	require.NoError(t, err)
	raw, err := parseCollectOutput(out, collectPlan.full)
	require.NoError(t, err)

	assert.Equal(t, "pane-1790346631000-a1b2c", raw.PaneIDs[withPane])
	assert.Equal(t, "pane-codex", raw.PaneIDs[codex])
	assert.Equal(t, "pane-real", raw.PaneIDs[inAValue], "a line inside another variable's value is not the variable")
	for name, pid := range map[string]int{
		"unsafe": unsafe, "only in args": onlyInArgs, "without": withoutPane, "only in a value": onlyInAValue,
	} {
		_, ok := raw.PaneIDs[pid]
		assert.False(t, ok, "%s: %v", name, raw.PaneIDs)
	}
}

// fakeMacOSProcess is one process as the macOS `ps` in
// installFakeMacOSTools reports it: Args is `ps -p <pid> -o command=` and
// Full is `ps -E -p <pid> -o command=`, which on macOS is the arguments, a
// space, and the environment's NAME=value entries joined by spaces (issue
// #263, checked on macOS 26.3.1).
type fakeMacOSProcess struct {
	Args string
	Full string
	PID  int
}

// installFakeMacOSTools puts a `uname` that says Darwin and a `ps` that
// answers the four forms collectScript uses on macOS first on PATH, so the
// script's macOS branch runs on any host. Paths in the fixtures are
// placeholders.
func installFakeMacOSTools(t *testing.T, procs []fakeMacOSProcess) {
	t.Helper()
	bin := t.TempDir()
	data := t.TempDir()
	var list strings.Builder
	for _, p := range procs {
		pid := strconv.Itoa(p.PID)
		listed := p.Args
		if listed == "" {
			listed = "claude" // gone by the time its arguments are read
		}
		list.WriteString(pid + " 1 " + listed + "\n")
		require.NoError(t, os.WriteFile(filepath.Join(data, pid+".args"), []byte(p.Args+"\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(data, pid+".full"), []byte(p.Full+"\n"), 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(data, "list"), []byte(list.String()), 0o600))

	fakePS := `#!/bin/sh
d='` + data + `'
case "$*" in
"-U "*" -o pid=,ppid=,command=") cat "$d/list" ;;
"-U "*" -o pid=,command=") awk '{ $2 = ""; print }' "$d/list" ;;
"-p "*" -o command=") cat "$d/$2.args" 2>/dev/null ;;
"-E -p "*" -o command=") cat "$d/$3.full" 2>/dev/null ;;
*) exit 1 ;;
esac
`
	writeExecutable(t, filepath.Join(bin, "ps"), fakePS)
	writeExecutable(t, filepath.Join(bin, "lsof"), "#!/bin/sh\nexit 0\n")
	writeExecutable(t, filepath.Join(bin, "tmux"), "#!/bin/sh\nexit 0\n")
	writeExecutable(t, filepath.Join(bin, "uname"), "#!/bin/sh\necho Darwin\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func writeExecutable(t *testing.T, path, script string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700)) //nolint:gosec // G306: it has to be executable
}

// On macOS the env probe reads `ps -E` (issue #263). Its output does not
// delimit anything, so the probe removes the arguments `ps -o command=`
// reports from the front and takes the value only when exactly one
// " PANEMUX_PANE_ID=" is left. The fixtures follow the output recorded on
// macOS 26.3.1 in issue #263: claude, codex's node wrapper and native binary
// show their environment; an Apple-signed binary shows none; a value can
// hide in an argument or in another variable's value.
func TestRunLocal_ReadsThePaneIDFromPsEOnMacOS(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	const env = "HOME=/Users/demo SHELL=/bin/zsh"
	codexWrapper := "node /Users/demo/.nvm/versions/node/v24.13.0/bin/codex -m gpt-5.5"
	codexNative := "/Users/demo/.nvm/versions/node/v24.13.0/lib/node_modules/@openai/codex/bin/codex -m gpt-5.5"
	installFakeMacOSTools(t, []fakeMacOSProcess{
		{PID: 101, Args: "claude", Full: "claude TERM=xterm-256color PANEMUX_PANE_ID=test-1 " + env},
		{PID: 102, Args: codexWrapper, Full: codexWrapper + " PANEMUX_PANE_ID=pane-1790346631000-a1b2c " + env},
		{PID: 103, Args: codexNative, Full: codexNative + " " + env + " PANEMUX_PANE_ID=pane-codex"},
		// An argument is not the environment.
		{PID: 104, Args: "node /Users/demo/claude/cli.js PANEMUX_PANE_ID=spoofed",
			Full: "node /Users/demo/claude/cli.js PANEMUX_PANE_ID=spoofed " + env},
		{PID: 105, Args: "node /Users/demo/claude/cli.js PANEMUX_PANE_ID=spoofed",
			Full: "node /Users/demo/claude/cli.js PANEMUX_PANE_ID=spoofed " + env + " PANEMUX_PANE_ID=pane-real"},
		// Another variable's value can hold the same text; two are ambiguous.
		{PID: 106, Args: "/tmp/scratch/claude 304",
			Full: "/tmp/scratch/claude 304 HOME=/tmp AAA=x PANEMUX_PANE_ID=evil PANEMUX_PANE_ID=test-1"},
		// An Apple-signed binary: the kernel returns no environment.
		{PID: 107, Args: "/bin/zsh -c claude", Full: "/bin/zsh -c claude"},
		// The arguments are not the front of the output (the process changed
		// between the two calls, or the output is not what was checked).
		{PID: 108, Args: "claude", Full: "codex PANEMUX_PANE_ID=pane-x " + env},
		{PID: 109, Args: "claude", Full: "claude-x PANEMUX_PANE_ID=pane-x " + env},
		// No arguments (the process is gone): the whole output would count
		// as its environment.
		{PID: 110, Args: "", Full: " PANEMUX_PANE_ID=pane-x " + env},
		// Values a pane is never given.
		{PID: 111, Args: "claude", Full: "claude PANEMUX_PANE_ID=pane/x " + env},
		{PID: 112, Args: "claude", Full: "claude PANEMUX_PANE_ID= " + env},
		{PID: 113, Args: "claude", Full: "claude PANEMUX_PANE_ID=" + strings.Repeat("a", 129) + " " + env},
		// A newline in the value must not start a row of its own.
		{PID: 114, Args: "claude", Full: "claude PANEMUX_PANE_ID=pane-a\n999 pane-evil " + env},
		{PID: 115, Args: "claude", Full: "claude " + env},
		// With no real variable, one occurrence inside another variable's
		// value cannot be told from the variable, and is read: accepted in
		// PR #269's review, since the value only claims a pane. Linux, which
		// reads NUL-separated entries, does not read these.
		{PID: 116, Args: "claude", Full: "claude HOME=/Users/demo AAA=x PANEMUX_PANE_ID=pane-other"},
		{PID: 117, Args: "claude", Full: "claude MSG=a\n PANEMUX_PANE_ID=pane-evil"},
		// Only a space directly before it counts, not a newline alone.
		{PID: 118, Args: "claude", Full: "claude MSG=a\nPANEMUX_PANE_ID=pane-nl"},
	})

	out, err := runLocal(context.Background(), collectScript)
	require.NoError(t, err)
	raw, err := parseCollectOutput(out, collectPlan.full)
	require.NoError(t, err)

	assert.Equal(t, map[int]string{
		101: "test-1",
		102: "pane-1790346631000-a1b2c",
		103: "pane-codex",
		105: "pane-real",
		116: "pane-other",
		117: "pane-evil",
	}, raw.PaneIDs)
}

// The `ps -E` reading is for macOS only: on another host whose /proc has no
// environ for the process, nothing is reported even when `ps -E` would
// print one.
//
//efficacy:exempt a guard: before this branch no host read ps -E, so it also held then
func TestRunLocal_ReadsPsEOnlyOnMacOS(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	installFakeMacOSTools(t, []fakeMacOSProcess{
		{PID: 999999999, Args: "claude", Full: "claude PANEMUX_PANE_ID=test-1"},
	})
	writeExecutable(t, filepath.Join(filepath.SplitList(os.Getenv("PATH"))[0], "uname"), "#!/bin/sh\necho Linux\n")

	out, err := runLocal(context.Background(), collectScript)
	require.NoError(t, err)
	raw, err := parseCollectOutput(out, collectPlan.full)
	require.NoError(t, err)

	assert.Empty(t, raw.PaneIDs)
}

// On macOS, sectionCWD queries every candidate agent PID in a single lsof
// invocation with -n -P instead of spawning lsof per PID (issue #408).
func TestRunLocal_CollectScriptBatchesLsofForCWDOnMacOS(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	bin := t.TempDir()
	cwdLog := filepath.Join(t.TempDir(), "lsof-cwd.log")

	fakePS := `#!/bin/sh
case "$*" in
"-U "*" -o pid=,ppid=,command=")
	printf '301 1 /usr/local/bin/claude\n'
	printf '302 1 /usr/local/bin/codex\n'
	;;
"-U "*" -o pid=,command=")
	printf '301 /usr/local/bin/claude\n'
	printf '302 /usr/local/bin/codex\n'
	;;
"-U "*" -o pid=,etime=,command=")
	exit 0
	;;
esac
`
	fakeLsof := `#!/bin/sh
printf '%s\n' "$*" >> '` + cwdLog + `'
printf 'p301\n'
printf 'fcwd\n'
printf 'n/workspace/user/my project\n'
printf 'p302\n'
printf 'fcwd\n'
printf 'n/workspace/user/api\n'
`
	writeExecutable(t, filepath.Join(bin, "ps"), fakePS)
	writeExecutable(t, filepath.Join(bin, "lsof"), fakeLsof)
	writeExecutable(t, filepath.Join(bin, "uname"), "#!/bin/sh\necho Darwin\n")
	writeExecutable(t, filepath.Join(bin, "tmux"), "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	out, err := runLocal(context.Background(), attentionScript)
	require.NoError(t, err)
	raw, err := parseCollectOutput(out, collectPlan.live)
	require.NoError(t, err)

	callsRaw, err := os.ReadFile(cwdLog)
	require.NoError(t, err)
	calls := strings.Split(strings.TrimSpace(string(callsRaw)), "\n")
	require.Len(t, calls, 1, "cwd section invokes lsof once for all candidate PIDs: %v", calls)
	assert.Equal(t, "-n -P -a -p 301,302 -d cwd -Fpn", calls[0])

	assert.Equal(t, map[int]string{
		301: "/workspace/user/my project",
		302: "/workspace/user/api",
	}, raw.ProcessCWDs)
}

//efficacy:exempt isolates host processes (issue #408); empty-home completion predates branch
func TestRunLocal_EmptyHomeStillCompletes(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	isolateEmptyProcesses(t)
	out, err := runLocal(context.Background(), collectScript)
	require.NoError(t, err)
	raw, err := parseCollectOutput(out, collectPlan.full)
	require.NoError(t, err)
	assert.Empty(t, claudeOf(raw).StateFiles)
	assert.Empty(t, claudeOf(raw).Transcripts)
}

func TestRunLocal_Errors(t *testing.T) {
	t.Run("home directory", func(t *testing.T) {
		homedir.SetFailingForTest(t, errors.New("no home"))
		_, err := runLocal(context.Background(), collectScript)
		assert.ErrorContains(t, err, "no home")
	})
	t.Run("script failure", func(t *testing.T) {
		homedir.SetForTest(t, t.TempDir())
		_, err := runLocal(context.Background(), "exit 3")
		assert.ErrorContains(t, err, "run task collection")
	})
}

// A probe the script starts in the background holds the script's stdout
// open. When the collection's context ends, runLocal returns at once rather
// than waiting for that probe to close stdout, and the probe is killed with
// the script instead of being left running.
func TestRunLocal_ReturnsWhenTheContextEndsWhileAChildHoldsStdout(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	pidFile := filepath.Join(t.TempDir(), "child.pid")

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := runLocal(ctx, "sleep 30 &\necho $! > '"+pidFile+"'\nwait\n")
	elapsed := time.Since(started)

	require.ErrorContains(t, err, "run task collection")
	assert.Less(t, elapsed, 5*time.Second, "returned without waiting for the child's stdout")

	raw, err := os.ReadFile(pidFile)
	require.NoError(t, err)
	childPID, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	require.NoError(t, err)
	assert.Eventually(t, func() bool { return !processRunning(childPID) }, 5*time.Second, 20*time.Millisecond,
		"the background child is killed with the script")
}

// processRunning reports whether pid is a process that has not exited. An
// exited child nobody has reaped yet still answers signal 0, so on Linux its
// state in /proc is read as well.
func processRunning(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	if runtime.GOOS != "linux" {
		return true
	}
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	return len(fields) > 0 && fields[0] != "Z"
}

// reconnectDialer's first dial waits for release and then answers with
// first; every later dial answers with later at once. It stands for a dial
// made with a host's old details that is still in flight when the host is
// edited, followed by the dial made with its new ones.
type reconnectDialer struct {
	release   chan struct{}
	firstDone chan struct{}
	first     *fakeConn
	firstErr  error
	later     *fakeConn
	calls     int
	mu        sync.Mutex
}

func (d *reconnectDialer) dial(string) (Conn, error) {
	d.mu.Lock()
	d.calls++
	call := d.calls
	d.mu.Unlock()
	if call > 1 {
		return d.later, nil
	}
	<-d.release
	defer close(d.firstDone)
	if d.firstErr != nil {
		return nil, d.firstErr
	}
	return d.first, nil
}

func (d *reconnectDialer) callCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

// A dial still in flight when the host is reconnected was made with the
// details the reconnect is meant to replace, so neither its failure nor its
// connection is kept (issue #272: editing a host that shows connecting…).
func TestReconnect_DiscardsTheDialInFlight(t *testing.T) {
	for _, tt := range []struct {
		firstErr error
		name     string
	}{
		{name: "the old dial fails", firstErr: errors.New("no such host")},
		{name: "the old dial succeeds"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			old := &fakeConn{output: minimalOutput("old")}
			fresh := &fakeConn{output: minimalOutput("new")}
			dialer := &reconnectDialer{
				release: make(chan struct{}), firstDone: make(chan struct{}),
				first: old, firstErr: tt.firstErr, later: fresh,
			}
			svc := New(Options{
				Hosts:       func() []string { return []string{"gpu-box"} },
				Dial:        dialer.dial,
				RunLocal:    localOutput(minimalOutput("l"), nil),
				HostTimeout: 20 * time.Millisecond,
			})
			defer svc.Close()

			first := hostResult(t, svc.Collect(context.Background()), "gpu-box")
			require.Equal(t, HostConnecting, first.Status)

			require.NoError(t, svc.Reconnect("gpu-box"))
			close(dialer.release)
			<-dialer.firstDone

			require.Eventually(t, func() bool {
				return hostResult(t, svc.Collect(context.Background()), "gpu-box").Status == HostOK
			}, 2*time.Second, 10*time.Millisecond)
			assert.Equal(t, 2, dialer.callCount(), "the host is dialed again after the reconnect")
			require.Eventually(t, func() bool { return old.closeCount() == 1 || tt.firstErr != nil },
				2*time.Second, 10*time.Millisecond, "the old dial's connection is closed")
			assert.Equal(t, 0, fresh.closeCount())
		})
	}
}

// stateOutput is a complete collection whose state section holds the given
// name and content pairs, with pid 5 running claude.
func stateOutput(files ...string) []byte {
	lines := []string{"::panemux-tasks v2", "::now 1000", "::section claude/state"}
	for i := 0; i+1 < len(files); i += 2 {
		lines = append(lines, "::file "+files[i], files[i+1])
	}
	lines = append(lines, "::section ps", "5 1 claude",
		"::section tmux", "::section cwd", "::section claude/transcripts", "::end")
	return fullOutput(lines...)
}

// An unreadable state file is reported on its host's result, and logged when
// it appears, when its reason changes and when it can be read again — not on
// every collection, which runs every few seconds while the dashboard is
// shown (issue #313).
// stateFileLogs keeps the log lines about state files, not the collect
// availability lines the same files cause (see availability_test.go).
func stateFileLogs(logs *[]string) func(format string, args ...any) {
	return func(format string, args ...any) {
		if line := fmt.Sprintf(format, args...); strings.Contains(line, ": state file ") {
			*logs = append(*logs, line)
		}
	}
}

func TestCollect_ReportsAndLogsUnreadableStateFilesWhenTheyChange(t *testing.T) {
	var (
		out    []byte
		runErr error
		logs   []string
	)
	svc := New(Options{
		RunLocal: func(context.Context, string) ([]byte, error) { return out, runErr },
		Now:      (&clock{now: collectedAt}).Now,
		Logf:     stateFileLogs(&logs),
	})
	defer svc.Close()
	collect := func(o []byte, err error) (HostResult, []string) {
		out, runErr, logs = o, err, nil
		return hostResult(t, collectAndProbe(svc), ""), logs
	}

	host, logged := collect(stateOutput("5.json", "{", "odd\x1b.json", "{"), nil)
	assert.Equal(t, []UnreadableStateFile{
		{
			SourceName: "5.json", File: "5.json", Reason: UnreadableNotJSON, Detail: "unexpected end of JSON input",
			PID: 5, Location: &Location{Kind: LocationOutside},
		},
		{SourceName: "odd\x1b.json", File: "odd�.json", Reason: UnreadableNotJSON, Detail: "unexpected end of JSON input"},
	}, host.UnreadableStateFiles)
	const prefix = "task collection on the panemux host: state file "
	assert.Equal(t, []string{
		prefix + `"5.json" cannot be read: not_json: "unexpected end of JSON input"`,
		prefix + `"odd�.json" cannot be read: not_json: "unexpected end of JSON input"`,
	}, logged)

	_, logged = collect(stateOutput("5.json", "{", "odd\x1b.json", "{"), nil)
	assert.Empty(t, logged, "nothing changed")

	host, logged = collect(nil, errors.New("sh: not found"))
	assert.Empty(t, host.UnreadableStateFiles)
	assert.Empty(t, logged, "a failed collection says nothing about the files")

	_, logged = collect(stateOutput("5.json", `{"pid":5}`, "odd\x1b.json", "{"), nil)
	assert.Equal(t, []string{
		`task collection on the panemux host: state file "5.json" cannot be read: invalid_session_id: "sessionId is missing"`,
	}, logged)

	host, logged = collect(stateOutput("5.json", `{"pid":5,"sessionId":"sess-a"}`), nil)
	assert.Empty(t, host.UnreadableStateFiles)
	assert.Equal(t, []string{
		`task collection on the panemux host: state file "5.json" can be read again or is gone`,
		`task collection on the panemux host: state file "odd�.json" can be read again or is gone`,
	}, logged)
}

// Two file names that differ only after the bound show the same bounded
// name, but they are still two files: each is logged once, not on every
// collection, and each is logged again when it alone can be read again.
func TestCollect_LogsUnreadableStateFilesByTheirFullName(t *testing.T) {
	var (
		out  []byte
		logs []string
	)
	svc := New(Options{
		RunLocal: func(context.Context, string) ([]byte, error) { return out, nil },
		Now:      (&clock{now: collectedAt}).Now,
		Logf:     stateFileLogs(&logs),
	})
	defer svc.Close()
	collect := func(o []byte) (HostResult, []string) {
		out, logs = o, nil
		return hostResult(t, collectAndProbe(svc), ""), logs
	}
	long := strings.Repeat("a", 140)
	both := stateOutput(long+"-one.json", "not json", long+"-two.json", `{"pid":0}`)

	host, logged := collect(both)
	require.Len(t, host.UnreadableStateFiles, 2)
	assert.Equal(t, host.UnreadableStateFiles[0].File, host.UnreadableStateFiles[1].File, "the bounded names collide")
	assert.Len(t, logged, 2)
	for range 4 {
		_, logged = collect(both)
		assert.Empty(t, logged, "nothing changed")
	}

	_, logged = collect(stateOutput(long+"-two.json", `{"pid":0}`))
	bounded := strings.Repeat("a", maxUnreadableFileName-1) + "…"
	assert.Equal(t, []string{
		`task collection on the panemux host: state file "` + bounded + `" can be read again or is gone`,
	}, logged)
}

// The attention collection lists running tasks only; the diagnostics come
// with the full collection, and the attention one does not log them twice.
func TestCollectAttention_DoesNotReportUnreadableStateFiles(t *testing.T) {
	var logs []string
	svc := New(Options{
		RunLocal: localOutput(stateOutput("5.json", "{"), nil),
		Now:      (&clock{now: collectedAt}).Now,
		Logf:     func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) },
	})
	defer svc.Close()
	snap := svc.CollectAttention(context.Background())
	assert.Empty(t, hostResult(t, snap, "").UnreadableStateFiles)
	assert.Empty(t, logs)
	require.Len(t, snap.Tasks, 1)
	assert.Equal(t, "local:claude:pid-5", snap.Tasks[0].ID)
}
