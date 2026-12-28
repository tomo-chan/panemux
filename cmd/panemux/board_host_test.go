package main

import (
	"context"
	"errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"io"
	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/agmsg"
	"panemux/internal/app"
	"panemux/internal/board"
	"panemux/internal/config"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/session"
	"strings"
	"sync"
	"testing"
	"time"
)

type boardCommandConn struct {
	mu    sync.Mutex
	reads int
	calls int
}

const testAgmsgProbePrefix = "::panemux-agmsg-probe\n"

func (c *boardCommandConn) Run(_ context.Context, cmd string, in io.Reader) ([]byte, error) {
	script, _ := io.ReadAll(in)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	switch {
	case strings.Contains(cmd, "board-send"):
		return nil, nil
	case strings.Contains(cmd, "board-agmsg-presence"):
		return []byte(testAgmsgProbePrefix + "yes"), nil
	case strings.Contains(cmd, "board-agmsg-version"):
		return []byte(testAgmsgProbePrefix + "1.2.0"), nil
	case strings.Contains(cmd, "$HOME"):
		return []byte(testAgmsgProbePrefix + "/remote/home/demo"), nil
	case strings.Contains(cmd, "--limit"):
		c.reads++
		return []byte("[]"), nil
	case strings.Contains(string(script), "::panemux-tasks"):
		var out strings.Builder
		out.WriteString("::panemux-tasks v2\n::now 1\n")
		for _, line := range strings.Split(string(script), "\n") {
			if section, ok := strings.CutPrefix(line, "echo '::section "); ok {
				out.WriteString("::section " + strings.TrimSuffix(section, "'") + "\n")
			}
		}
		out.WriteString("::end\n")
		return []byte(out.String()), nil
	default:
		return nil, errors.New("unexpected host execution")
	}
}
func (*boardCommandConn) Ping(context.Context) error { return nil }
func (*boardCommandConn) Close() error               { return nil }
func (*boardCommandConn) InspectGitContext(context.Context, string) (session.GitContext, error) {
	return session.GitContext{}, nil
}

type boardTestLaunch struct{}

func (boardTestLaunch) Launch(context.Context, app.LaunchRequest) (app.Launched, error) {
	return app.Launched{}, errors.New("launch is outside the board test")
}
func (boardTestLaunch) Resume(context.Context, string, string, string) (app.Launched, error) {
	return app.Launched{}, errors.New("resume is outside the board test")
}
func (boardTestLaunch) CanLaunch(string) bool  { return false }
func (boardTestLaunch) LaunchAgents() []string { return nil }

func newBoardTaskService(pool *hostexec.Pool, hosts func() []string) *app.Service {
	return app.New(app.Options{
		Execution: hostlink.NewHostExecution(pool),
		Observer: hostlink.New(hostlink.Options{
			Registrations: agent.Registrations(),
			Execution:     pool,
		}),
		TaskLauncher:  boardTestLaunch{},
		Registrations: agent.Registrations(),
		Hosts:         hosts,
	})
}

func TestBoardHostWithoutPanesSharesTaskConnectionAndRecovers(t *testing.T) {
	isolatedHome(t)
	now := time.Unix(1, 0)
	dials := 0
	c := &boardCommandConn{}
	p := hostexec.New(hostexec.Options{Hosts: func() []string { return []string{"dev"} },
		Now: func() time.Time { return now },
		Dial: func(string) (hostexec.Conn, error) {
			dials++
			if dials == 1 {
				return nil, errors.New("offline")
			}
			return c, nil
		}})
	t.Cleanup(p.Close)
	cfg := boardEnabledConfig(paneConfig("local-agent"))
	cfg.SSHConnections = map[string]config.SSHConnection{"dev": {}}
	relay := setupBoard(cfg, p, nil)
	_, err := p.Connect(context.Background(), "dev")
	require.Error(t, err)
	relay.Poll(context.Background())
	require.Equal(t, 0, c.reads)
	require.Equal(t, 1, dials)
	now = now.Add(time.Minute)
	require.Eventually(t, func() bool {
		relay.Poll(context.Background())
		return c.reads == 1
	}, time.Second, time.Millisecond)
	require.Equal(t, 1, c.reads)
	require.Equal(t, 2, dials)
	svc := newBoardTaskService(p, func() []string { return []string{"dev"} })
	t.Cleanup(svc.Close)
	result, _ := svc.CollectHostLive(context.Background(), "dev")
	require.Equal(t, app.HostOK, result.Status, result.Error)
	relay.Poll(context.Background())
	require.Equal(t, 2, dials, "tasks and board must reuse the same connection without a remote pane")
}
func TestBoardPaneHostMatchesOnlyConfiguredName(t *testing.T) {
	cfg := &config.Config{Data: config.Data{SSHConnections: map[string]config.SSHConnection{"local": {}, "dev": {}}}}
	for _, kind := range []string{"ssh", "ssh_tmux"} {
		got, ok := boardHostForPane(cfg, &config.PaneConfig{Type: kind, Connection: "dev"})
		require.True(t, ok)
		assert.Equal(t, host.Host("dev"), got)
		got, ok = boardHostForPane(cfg, &config.PaneConfig{Type: kind, Connection: "local"})
		require.True(t, ok)
		assert.Equal(t, "ssh:local", got.BoardID())
		_, ok = boardHostForPane(cfg, &config.PaneConfig{Type: kind, Connection: "ssh-config-only"})
		assert.False(t, ok)
	}
	got, ok := boardHostForPane(cfg, &config.PaneConfig{Type: "tmux"})
	require.True(t, ok)
	assert.Equal(t, host.Local, got)
}
func TestBoardExcludedPaneWarnsWithConfigurationRemedy(t *testing.T) {
	isolatedHome(t)
	logs := captureBoardLog(t)
	pane := paneConfig("excluded")
	pane.Type = "ssh"
	pane.Connection = "ssh-config-only"
	cfg := boardEnabledConfig(pane)
	p := hostexec.New(hostexec.Options{})
	defer p.Close()
	relay := setupBoard(cfg, p, nil)
	require.NotNil(t, relay)
	require.NotContains(t, configuredBoardPanes(cfg, false), "excluded")
	assert.Contains(t, logs.String(), "ssh_connections")
	assert.Contains(t, logs.String(), "ssh-config-only")
}

func TestHostPathResolutionUsesLocalRunner(t *testing.T) {
	home := isolatedHome(t)
	pool := hostexec.New(hostexec.Options{})
	defer pool.Close()
	path, err := agmsg.ResolveRemoteAgmsgPath(context.Background(), host.Bind(pool, host.Local), "~/agmsg")
	require.NoError(t, err)
	require.Equal(t, home+"/agmsg", path)
}

func TestBoardPendingDialDoesNotDelayHealthyHost(t *testing.T) {
	isolatedHome(t)
	blocked := make(chan struct{})
	defer close(blocked)
	live := &boardCommandConn{}
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"a-unused", "b-live"} },
		Dial: func(name string) (hostexec.Conn, error) {
			if name == "a-unused" {
				<-blocked
				return nil, errors.New("offline")
			}
			return live, nil
		},
	})
	defer pool.Close()
	_, err := pool.Connect(context.Background(), "b-live")
	require.NoError(t, err)
	cfg := boardEnabledConfig(paneConfig("local-agent"))
	cfg.SSHConnections = map[string]config.SSHConnection{"a-unused": {}, "b-live": {}}
	relay := setupBoard(cfg, pool, nil)
	for range 2 {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		started := time.Now()
		require.Error(t, relay.Poll(ctx))
		cancel()
		require.Less(t, time.Since(started), 250*time.Millisecond, "a pending dial must not consume the poll deadline")
	}
	require.Equal(t, 2, live.reads)
}

func TestBoardSendWaitsForDialBeforePollAndAfterConnectionLoss(t *testing.T) {
	for _, state := range []string{"initial", "reconnect", "dropped"} {
		t.Run(state, func(t *testing.T) {
			isolatedHome(t)
			gate, started := make(chan struct{}), make(chan struct{}, 1)
			if state != "initial" {
				close(gate)
			}
			defer func() {
				select {
				case <-gate:
				default:
					close(gate)
				}
			}()
			conn := &boardCommandConn{}
			pool := hostexec.New(hostexec.Options{Hosts: func() []string { return []string{"dev"} },
				Dial: func(string) (hostexec.Conn, error) { started <- struct{}{}; <-gate; return conn, nil }})
			defer pool.Close()
			pane := paneConfig("remote-agent")
			pane.Type, pane.Connection = "ssh", "dev"
			cfg := boardEnabledConfig(pane)
			cfg.SSHConnections = map[string]config.SSHConnection{"dev": {}}
			relay := setupBoard(cfg, pool, nil)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if state != "initial" {
				_, err := pool.Connect(ctx, "dev")
				require.NoError(t, err)
				<-started
				require.NoError(t, relay.Poll(ctx))
				if state == "reconnect" {
					require.NoError(t, pool.Reconnect("dev"))
				} else {
					_, err = pool.Run(ctx, "dev", "force transport failure")
					require.Error(t, err)
				}
				gate = make(chan struct{})
			}
			done := make(chan error, 1)
			go func() { _, err := relay.Broadcast(ctx, board.SystemID, []string{"remote-agent"}, "hello"); done <- err }()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("send did not start a dial")
			}
			select {
			case err := <-done:
				t.Fatalf("send returned before dial completion: %v", err)
			default:
			}
			close(gate)
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal("send did not finish after dial completion")
			}
		})
	}
}

func TestTaskServiceBorrowsSharedExecutionLifetime(t *testing.T) {
	conn := &boardCommandConn{}
	pool := hostexec.New(hostexec.Options{Hosts: func() []string { return []string{"dev"} },
		Dial: func(string) (hostexec.Conn, error) { return conn, nil }})
	defer pool.Close()
	svc := newBoardTaskService(pool, nil)
	svc.Close()
	_, err := pool.Run(context.Background(), "dev", "", "--limit")
	require.NoError(t, err, "closing a consumer must not close the caller-owned executor")
}

func TestBuildServerServicesWiresSharedHosts(t *testing.T) {
	isolatedHome(t)
	cfg := config.Default()
	srv, relay := buildServerServices(cfg, session.NewManager())
	require.NotNil(t, srv)
	require.Nil(t, relay, "a disabled Agent Board must not compose a relay")
	require.NoError(t, srv.Shutdown(context.Background()))
}

func TestBuildServerServicesComposesRelayForEnabledBoardWithoutPanes(t *testing.T) {
	isolatedHome(t)
	cfg := boardEnabledConfig()
	srv, relay := buildServerServices(cfg, session.NewManager())
	require.NotNil(t, srv)
	require.NotNil(t, relay, "an enabled Agent Board relays while the server runs, even with no pane or browser")
	require.NoError(t, srv.Shutdown(context.Background()))
}
