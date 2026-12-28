package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"panemux/internal/agmsg"
	"panemux/internal/config"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
	"panemux/internal/session"
)

// shellEndpointConn is the test endpoint half of hostexec.Conn: it executes
// the same sh -s command shape an SSH exec channel receives, with HOME pointing
// at one test-owned endpoint directory so independent endpoints keep independent
// agmsg stores on this machine.
type shellEndpointConn struct {
	home string

	mu             sync.Mutex
	presenceProbes int
}

func (c *shellEndpointConn) Run(ctx context.Context, cmd string, in io.Reader) ([]byte, error) {
	if strings.Contains(cmd, "board-agmsg-presence") {
		c.mu.Lock()
		c.presenceProbes++
		c.mu.Unlock()
	}
	//nolint:gosec // test fixture executes panemux's production-quoted fixed command shape in a test-owned endpoint
	command := exec.CommandContext(ctx, "sh", "-c", cmd)
	command.Stdin = in
	env := make([]string, 0, len(os.Environ())+1)
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "HOME=") {
			env = append(env, item)
		}
	}
	command.Env = append(env, "HOME="+c.home)
	return command.Output()
}

func (c *shellEndpointConn) Ping(context.Context) error { return nil }
func (c *shellEndpointConn) Close() error               { return nil }
func (c *shellEndpointConn) InspectGitContext(context.Context, string) (session.GitContext, error) {
	return session.GitContext{}, nil
}

func (c *shellEndpointConn) presenceProbeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.presenceProbes
}

func installRelayFixtureAgmsg(t *testing.T, home string, nextID int) {
	t.Helper()
	root := filepath.Join(home, ".agents", "skills", "agmsg")
	scripts := filepath.Join(root, "scripts")
	require.NoError(t, os.MkdirAll(scripts, 0o700))
	for _, name := range []string{"api.sh", "send.sh"} {
		source, err := os.ReadFile(filepath.Join("..", "..", "frontend", "e2e", "fixtures", "agmsg", "scripts", name))
		require.NoError(t, err)
		//nolint:gosec // the fixture scripts must be executable, and the root is test-owned
		require.NoError(t, os.WriteFile(filepath.Join(scripts, name), source, 0o700))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "VERSION"), []byte(agmsg.TestedAgmsgVersion+"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "next_id"), []byte(strconv.Itoa(nextID)+"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "messages.jsonl"), nil, 0o600))
}

func seedRelayFixtureRow(t *testing.T, home, id, from, to, body string) {
	t.Helper()
	store := filepath.Join(home, ".agents", "skills", "agmsg", "messages.jsonl")
	file, err := os.OpenFile(store, os.O_APPEND|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	rowFormat := `{"type":"message_sent","id":"%s","team":"panemux",` +
		`"from":"%s","to":"%s","body":"%s","at":"2026-01-01T00:00:00Z"}` + "\n"
	_, err = fmt.Fprintf(file, rowFormat, id, from, to, body)
	require.NoError(t, err)
	require.NoError(t, file.Close())
}

func relayFixtureBodyCount(t *testing.T, home, body string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".agents", "skills", "agmsg", "messages.jsonl"))
	require.NoError(t, err)
	return strings.Count(string(data), `"body":"`+body+`"`)
}

type relayCompositionFixture struct {
	cfg       *config.Config
	pool      *hostexec.Pool
	tools     *hosttools.Service
	endpoints map[string]*shellEndpointConn
	localHome string
}

func newRelayCompositionFixture(t *testing.T, endpointNames ...string) *relayCompositionFixture {
	t.Helper()
	home := isolatedHome(t)
	installRelayFixtureAgmsg(t, home, 100)

	cfg := boardEnabledConfig()
	endpoints := map[string]*shellEndpointConn{}
	for _, name := range endpointNames {
		endpoints[name] = &shellEndpointConn{home: t.TempDir()}
	}
	cfg.SSHConnections = map[string]config.SSHConnection{}
	hostNames := func() []string {
		names := make([]string, 0, len(cfg.SSHConnections))
		for name := range cfg.SSHConnections {
			names = append(names, name)
		}
		return names
	}
	pool := hostexec.New(hostexec.Options{
		Hosts: hostNames,
		Dial: func(name string) (hostexec.Conn, error) {
			endpoint := endpoints[cfg.SSHConnections[name].Host]
			if endpoint == nil {
				return nil, fmt.Errorf("unknown test endpoint for %q", name)
			}
			return endpoint, nil
		},
	})
	t.Cleanup(pool.Close)
	tools := hosttools.New(hosttools.Options{
		Hosts: hostNames,
		Tools: map[hosttools.ID]hosttools.Tool{
			hosttools.AgmsgTool: agmsg.NewTool(agmsg.ToolOptions{Execution: pool, Input: pool}),
		},
	})
	t.Cleanup(tools.Close)
	return &relayCompositionFixture{cfg: cfg, pool: pool, tools: tools, endpoints: endpoints, localHome: home}
}

func (f *relayCompositionFixture) pointDevAt(t *testing.T, endpoint string) {
	t.Helper()
	f.cfg.SSHConnections["dev"] = config.SSHConnection{Host: endpoint, User: "demo"}
	f.pool.Forget("dev")
	_, err := f.pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
}

func TestRelayConnectionReplacementDoesNotCarryCursorAcrossEndpoints(t *testing.T) {
	fixture := newRelayCompositionFixture(t, "endpoint-a.invalid", "endpoint-b.invalid")

	fixture.cfg.SSHConnections["dev"] = config.SSHConnection{Host: "endpoint-a.invalid", User: "demo"}
	_, err := fixture.pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	endpointA := fixture.endpoints["endpoint-a.invalid"]
	endpointB := fixture.endpoints["endpoint-b.invalid"]
	installRelayFixtureAgmsg(t, endpointA.home, 2000)
	installRelayFixtureAgmsg(t, endpointB.home, 2000)
	seedRelayFixtureRow(t, endpointA.home, "2001", "worker", "orch@local", "endpoint-a-first")

	relay := setupBoard(fixture.cfg, fixture.pool, fixture.tools, func(visit func(*config.Config)) { visit(fixture.cfg) })
	require.NotNil(t, relay)
	require.NoError(t, relay.Poll(context.Background()))
	cursor := ""
	for _, entry := range relay.Cursors() {
		if entry.Host == "ssh:dev" {
			cursor = entry.Cursor
		}
	}
	require.Equal(t, "2001", cursor)

	fixture.pointDevAt(t, "endpoint-b.invalid")
	for _, row := range []struct{ id, body string }{
		{"2000", "endpoint-b-2000"},
		{"2001", "endpoint-b-2001"},
		{"2002", "endpoint-b-2002"},
	} {
		seedRelayFixtureRow(t, endpointB.home, row.id, "worker", "orch@local", row.body)
	}

	require.NoError(t, relay.Poll(context.Background()))

	for _, body := range []string{"endpoint-b-2000", "endpoint-b-2001", "endpoint-b-2002"} {
		require.Equal(t, 1, relayFixtureBodyCount(t, fixture.localHome, body),
			"endpoint replacement must neither skip nor duplicate %s", body)
	}

	entry := fixture.cfg.SSHConnections["dev"]
	entry.Password = "rotated-password"
	fixture.cfg.SSHConnections["dev"] = entry
	fixture.pool.Forget("dev")
	_, err = fixture.pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	seedRelayFixtureRow(t, endpointB.home, "2003", "worker", "orch@local", "endpoint-b-2003")
	require.NoError(t, relay.Poll(context.Background()))
	require.Equal(t, 1, relayFixtureBodyCount(t, fixture.localHome, "endpoint-b-2003"))
	require.Equal(t, 1, relayFixtureBodyCount(t, fixture.localHome, "endpoint-b-2002"),
		"an authentication-only edit must not replay the old endpoint window")
}

func TestRelayManualAgmsgInstallIsDiscoveredAfterConfirmedAbsence(t *testing.T) {
	oldRetryAfter := boardAbsentRetryAfter
	boardAbsentRetryAfter = 30 * time.Millisecond
	t.Cleanup(func() { boardAbsentRetryAfter = oldRetryAfter })

	fixture := newRelayCompositionFixture(t, "endpoint-a.invalid")
	fixture.cfg.SSHConnections["dev"] = config.SSHConnection{Host: "endpoint-a.invalid", User: "demo"}
	_, err := fixture.pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	endpoint := fixture.endpoints["endpoint-a.invalid"]

	relay := setupBoard(fixture.cfg, fixture.pool, fixture.tools, func(visit func(*config.Config)) { visit(fixture.cfg) })
	require.NotNil(t, relay)
	require.NoError(t, relay.Poll(context.Background()))
	firstProbeCount := endpoint.presenceProbeCount()
	require.Equal(t, 1, firstProbeCount, "the first poll should confirm absence exactly once")

	installRelayFixtureAgmsg(t, endpoint.home, 3000)
	seedRelayFixtureRow(t, endpoint.home, "3001", "worker", "orch@local", "manual-install-delivered")

	require.Eventually(t, func() bool {
		_ = relay.Poll(context.Background())
		return relayFixtureBodyCount(t, fixture.localHome, "manual-install-delivered") == 1
	}, time.Second, 10*time.Millisecond, "a manually installed agmsg must be rediscovered without restarting panemux")
	require.Equal(t, firstProbeCount+1, endpoint.presenceProbeCount(),
		"rediscovery should use one bounded retry probe, not probe on every relay poll")
}
