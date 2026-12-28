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
	"panemux/internal/board"
	"panemux/internal/config"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
	"panemux/internal/session"
	"panemux/internal/sshconfig"
)

// shellEndpointConn is the test endpoint half of hostexec.Conn: it executes
// the same sh -s command shape an SSH exec channel receives, with HOME pointing
// at one test-owned endpoint directory so independent endpoints keep independent
// agmsg stores on this machine.
type shellEndpointConn struct {
	home     string
	identity string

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
func (c *shellEndpointConn) EndpointIdentity() string   { return c.identity }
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

func relayFixtureHasBodyCount(home, body string, want int) bool {
	data, err := os.ReadFile(filepath.Join(home, ".agents", "skills", "agmsg", "messages.jsonl"))
	return err == nil && strings.Count(string(data), `"body":"`+body+`"`) == want
}

func writeRelayFixtureSSHConfig(t *testing.T, home, contents string, modTime time.Time) {
	t.Helper()
	path := filepath.Join(home, ".ssh", "config")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	require.NoError(t, os.Chtimes(path, modTime, modTime))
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
		endpoints[name] = &shellEndpointConn{home: t.TempDir(), identity: "sshkey:demo@test-endpoint:" + name}
	}
	cfg.SSHConnections = map[string]config.SSHConnection{}
	fixture := &relayCompositionFixture{cfg: cfg, endpoints: endpoints, localHome: home}
	fixture.restartConnections(t)
	return fixture
}

func relayFixtureHostNames(cfg *config.Config) func() []string {
	return func() []string {
		names := make([]string, 0, len(cfg.SSHConnections))
		for name := range cfg.SSHConnections {
			names = append(names, name)
		}
		return names
	}
}

// restartConnections discards every pooled connection and host-tool worker the
// way a panemux restart does, while keeping the same test endpoints, config,
// home, cursor file, and agmsg stores.
func (f *relayCompositionFixture) restartConnections(t *testing.T) {
	t.Helper()
	if f.pool != nil {
		f.pool.Close()
	}
	if f.tools != nil {
		f.tools.Close()
	}
	hostNames := relayFixtureHostNames(f.cfg)
	pool := hostexec.New(hostexec.Options{
		Hosts: hostNames,
		Dial: func(name string) (hostexec.Conn, error) {
			resolved, err := session.ResolveSSHConfig(name, f.cfg.SSHConnections, sshconfig.DefaultPath())
			if err != nil {
				return nil, err
			}
			endpoint := f.endpoints[resolved.Host]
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
	f.pool = pool
	f.tools = tools
}

func (f *relayCompositionFixture) pointDevAt(endpoint string) {
	f.cfg.SSHConnections["dev"] = config.SSHConnection{Host: endpoint, User: "demo"}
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

	fixture.pointDevAt("endpoint-b.invalid")
	for _, row := range []struct{ id, body string }{
		{"2000", "endpoint-b-2000"},
		{"2001", "endpoint-b-2001"},
		{"2002", "endpoint-b-2002"},
	} {
		seedRelayFixtureRow(t, endpointB.home, row.id, "worker", "orch@local", row.body)
	}

	require.Eventually(t, func() bool {
		_ = relay.Poll(context.Background())
		for _, body := range []string{"endpoint-b-2000", "endpoint-b-2001", "endpoint-b-2002"} {
			if !relayFixtureHasBodyCount(fixture.localHome, body, 1) {
				return false
			}
		}
		return true
	}, 2*time.Second, 10*time.Millisecond,
		"endpoint replacement must neither skip nor duplicate the replacement store")

	entry := fixture.cfg.SSHConnections["dev"]
	entry.Password = "rotated-password"
	fixture.cfg.SSHConnections["dev"] = entry
	// Reconnect is the production host-menu/config-write invalidation path; the
	// endpoint replacement scenarios above never use it.
	require.NoError(t, fixture.pool.Reconnect("dev"))
	_, err = fixture.pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	seedRelayFixtureRow(t, endpointB.home, "2003", "worker", "orch@local", "endpoint-b-2003")
	require.NoError(t, relay.Poll(context.Background()))
	require.Equal(t, 1, relayFixtureBodyCount(t, fixture.localHome, "endpoint-b-2003"))
	require.Equal(t, 1, relayFixtureBodyCount(t, fixture.localHome, "endpoint-b-2002"),
		"an authentication-only edit must not replay the old endpoint window")
}

func TestRelaySSHConfigEndpointReplacementUsesReplacementConnection(t *testing.T) {
	fixture := newRelayCompositionFixture(t, "endpoint-a.invalid", "endpoint-b.invalid")
	writeRelayFixtureSSHConfig(t, fixture.localHome,
		"Host dev\n  HostName endpoint-a.invalid\n  User demo\n", time.Unix(100, 0))
	fixture.cfg.SSHConnections["dev"] = config.SSHConnection{}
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
	require.Equal(t, 1, relayFixtureBodyCount(t, fixture.localHome, "endpoint-a-first"))

	writeRelayFixtureSSHConfig(t, fixture.localHome,
		"Host dev\n  HostName endpoint-b.invalid\n  User demo\n", time.Unix(200, 0))
	for _, row := range []struct{ id, body string }{
		{"2000", "endpoint-b-2000"},
		{"2001", "endpoint-b-2001"},
		{"2002", "endpoint-b-2002"},
	} {
		seedRelayFixtureRow(t, endpointB.home, row.id, "worker", "orch@local", row.body)
	}

	require.Eventually(t, func() bool {
		_ = relay.Poll(context.Background())
		return relayFixtureHasBodyCount(fixture.localHome, "endpoint-b-2000", 1) &&
			relayFixtureHasBodyCount(fixture.localHome, "endpoint-b-2001", 1) &&
			relayFixtureHasBodyCount(fixture.localHome, "endpoint-b-2002", 1)
	}, 2*time.Second, 10*time.Millisecond, "editing the SSH config endpoint must redial and relay the replacement store")
	require.Equal(t, 1, relayFixtureBodyCount(t, fixture.localHome, "endpoint-a-first"),
		"the old store must not be reread under the replacement endpoint")
}

func TestRelayProxyRouteResolutionFailureDoesNotMoveEstablishedEndpoint(t *testing.T) {
	fixture := newRelayCompositionFixture(t, "endpoint-a.invalid")
	writeRelayFixtureSSHConfig(t, fixture.localHome,
		"Host jump\n  HostName jump.invalid\n  User jumpuser\n\n"+
			"Host dev\n  HostName endpoint-a.invalid\n  User demo\n  ProxyJump jump\n", time.Unix(100, 0))
	fixture.cfg.SSHConnections["dev"] = config.SSHConnection{}
	_, err := fixture.pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	endpoint := fixture.endpoints["endpoint-a.invalid"]
	installRelayFixtureAgmsg(t, endpoint.home, 2000)
	seedRelayFixtureRow(t, endpoint.home, "2001", "worker", "orch@local", "before-proxy-edit")

	relay := setupBoard(fixture.cfg, fixture.pool, fixture.tools, func(visit func(*config.Config)) { visit(fixture.cfg) })
	require.NotNil(t, relay)
	require.NoError(t, relay.Poll(context.Background()))
	require.Equal(t, 1, relayFixtureBodyCount(t, fixture.localHome, "before-proxy-edit"))

	writeRelayFixtureSSHConfig(t, fixture.localHome,
		"Host dev\n  HostName endpoint-a.invalid\n  User demo\n  ProxyJump jump\n", time.Unix(200, 0))
	seedRelayFixtureRow(t, endpoint.home, "2002", "worker", "orch@local", "after-proxy-edit")
	require.Eventually(t, func() bool {
		_ = relay.Poll(context.Background())
		return relayFixtureHasBodyCount(fixture.localHome, "after-proxy-edit", 1)
	}, 2*time.Second, 10*time.Millisecond,
		"a missing ProxyJump alias must not move or suspend the established endpoint")
	require.Equal(t, 1, relayFixtureBodyCount(t, fixture.localHome, "before-proxy-edit"))
}

func TestRelayReplacementEndpointFirstReadBackfillsBacklog(t *testing.T) {
	fixture := newRelayCompositionFixture(t, "endpoint-a.invalid", "endpoint-b.invalid")
	writeRelayFixtureSSHConfig(t, fixture.localHome,
		"Host dev\n  HostName endpoint-a.invalid\n  User demo\n", time.Unix(100, 0))
	fixture.cfg.SSHConnections["dev"] = config.SSHConnection{}
	_, err := fixture.pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	endpointA := fixture.endpoints["endpoint-a.invalid"]
	endpointB := fixture.endpoints["endpoint-b.invalid"]
	installRelayFixtureAgmsg(t, endpointA.home, 2000)
	installRelayFixtureAgmsg(t, endpointB.home, 3000)
	seedRelayFixtureRow(t, endpointA.home, "2001", "worker", "orch@local", "endpoint-a-first")

	relay := setupBoard(fixture.cfg, fixture.pool, fixture.tools, func(visit func(*config.Config)) { visit(fixture.cfg) })
	require.NotNil(t, relay)
	require.NoError(t, relay.Poll(context.Background()))
	require.Equal(t, 1, relayFixtureBodyCount(t, fixture.localHome, "endpoint-a-first"))

	writeRelayFixtureSSHConfig(t, fixture.localHome,
		"Host dev\n  HostName endpoint-b.invalid\n  User demo\n", time.Unix(200, 0))
	for i := 1; i <= 250; i++ {
		seedRelayFixtureRow(t, endpointB.home, fmt.Sprintf("3%03d", i), "worker", "orch@local",
			fmt.Sprintf("endpoint-b-backlog-%03d", i))
	}
	require.Eventually(t, func() bool {
		_ = relay.Poll(context.Background())
		return relayFixtureHasBodyCount(fixture.localHome, "endpoint-b-backlog-001", 1) &&
			relayFixtureHasBodyCount(fixture.localHome, "endpoint-b-backlog-250", 1)
	}, 10*time.Second, 20*time.Millisecond,
		"the first read from a replacement endpoint must use the cold-start backfill window")
}

func TestRelayEndpointRoundTripThroughConfigDoesNotReplay(t *testing.T) {
	fixture := newRelayCompositionFixture(t, "endpoint-a.invalid", "endpoint-b.invalid")
	writeRelayFixtureSSHConfig(t, fixture.localHome,
		"Host dev\n  HostName endpoint-a.invalid\n  User demo\n", time.Unix(100, 0))
	fixture.cfg.SSHConnections["dev"] = config.SSHConnection{}
	_, err := fixture.pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	endpointA := fixture.endpoints["endpoint-a.invalid"]
	endpointB := fixture.endpoints["endpoint-b.invalid"]
	installRelayFixtureAgmsg(t, endpointA.home, 2000)
	installRelayFixtureAgmsg(t, endpointB.home, 3000)
	seedRelayFixtureRow(t, endpointA.home, "2001", "worker", "orch@local", "endpoint-a-first")

	relay := setupBoard(fixture.cfg, fixture.pool, fixture.tools, func(visit func(*config.Config)) { visit(fixture.cfg) })
	require.NotNil(t, relay)
	require.NoError(t, relay.Poll(context.Background()))
	require.Equal(t, 1, relayFixtureBodyCount(t, fixture.localHome, "endpoint-a-first"))

	writeRelayFixtureSSHConfig(t, fixture.localHome,
		"Host dev\n  HostName endpoint-b.invalid\n  User demo\n", time.Unix(200, 0))
	require.Eventually(t, func() bool {
		_ = relay.Poll(context.Background())
		return endpointB.presenceProbeCount() > 0
	}, 2*time.Second, 10*time.Millisecond, "the replacement endpoint should become the active connection")

	writeRelayFixtureSSHConfig(t, fixture.localHome,
		"Host dev\n  HostName endpoint-a.invalid\n  User demo\n", time.Unix(300, 0))
	seedRelayFixtureRow(t, endpointA.home, "2002", "worker", "orch@local", "endpoint-a-second")
	require.Eventually(t, func() bool {
		_ = relay.Poll(context.Background())
		return relayFixtureHasBodyCount(fixture.localHome, "endpoint-a-second", 1)
	}, 2*time.Second, 10*time.Millisecond)
	require.Equal(t, 1, relayFixtureBodyCount(t, fixture.localHome, "endpoint-a-first"),
		"returning to endpoint A must resume its own cursor rather than replaying its backlog")
}

func writeRelayFixtureLegacyCursor(t *testing.T, home string) {
	t.Helper()
	path, err := board.DefaultCursorFilePath()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, board.SaveCursorFile(path, []board.CursorEntry{{
		Host: "ssh:dev", Team: "panemux", Cursor: "legacy",
	}}))
}

func TestRelayLegacyCursorIsNotAdoptedBeforeEndpointIdentityExists(t *testing.T) {
	fixture := newRelayCompositionFixture(t, "endpoint-a.invalid")
	fixture.cfg.SSHConnections["dev"] = config.SSHConnection{}
	writeRelayFixtureLegacyCursor(t, fixture.localHome)

	relay := setupBoard(fixture.cfg, fixture.pool, fixture.tools, func(visit func(*config.Config)) { visit(fixture.cfg) })
	require.NotNil(t, relay)
	_ = relay.Poll(context.Background())

	path, err := board.DefaultCursorFilePath()
	require.NoError(t, err)
	entries, err := board.LoadCursorFile(path)
	require.NoError(t, err)
	require.Equal(t, []board.CursorEntry{{Host: "ssh:dev", Team: "panemux", Cursor: "legacy"}}, entries,
		"an unreachable or unidentified destination must not take ownership of a legacy cursor")
}

func TestRelayLegacyCursorAdoptionIsDurableAcrossQuietRestart(t *testing.T) {
	fixture := newRelayCompositionFixture(t, "endpoint-a.invalid", "endpoint-b.invalid")
	fixture.cfg.SSHConnections["dev"] = config.SSHConnection{Host: "endpoint-a.invalid", User: "demo"}
	_, err := fixture.pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	endpointA := fixture.endpoints["endpoint-a.invalid"]
	endpointB := fixture.endpoints["endpoint-b.invalid"]
	installRelayFixtureAgmsg(t, endpointA.home, 2000)
	installRelayFixtureAgmsg(t, endpointB.home, 3000)
	writeRelayFixtureLegacyCursor(t, fixture.localHome)

	first := setupBoard(fixture.cfg, fixture.pool, fixture.tools, func(visit func(*config.Config)) { visit(fixture.cfg) })
	require.NotNil(t, first)
	require.NoError(t, first.Poll(context.Background()), "a quiet first endpoint poll still adopts the legacy cursor")

	path, err := board.DefaultCursorFilePath()
	require.NoError(t, err)
	entries, err := board.LoadCursorFile(path)
	require.NoError(t, err)
	require.Equal(t, []board.CursorEntry{{
		Host: "ssh:dev", Team: "panemux", Cursor: "legacy", Endpoint: endpointA.identity,
	}}, entries, "adoption must reach the cursor file even when the first confirmed poll has no rows")

	fixture.pointDevAt("endpoint-b.invalid")
	fixture.restartConnections(t)
	for _, row := range []struct{ id, body string }{
		{"b-before", "endpoint-b-before"},
		{"legacy", "endpoint-b-collision"},
		{"b-new", "endpoint-b-new"},
	} {
		seedRelayFixtureRow(t, endpointB.home, row.id, "worker", "orch@local", row.body)
	}
	restarted := setupBoard(fixture.cfg, fixture.pool, fixture.tools,
		func(visit func(*config.Config)) { visit(fixture.cfg) })
	require.NotNil(t, restarted)
	require.Eventually(t, func() bool {
		_ = restarted.Poll(context.Background())
		return relayFixtureHasBodyCount(fixture.localHome, "endpoint-b-before", 1) &&
			relayFixtureHasBodyCount(fixture.localHome, "endpoint-b-collision", 1) &&
			relayFixtureHasBodyCount(fixture.localHome, "endpoint-b-new", 1)
	}, 2*time.Second, 10*time.Millisecond,
		"after a quiet restart the replacement endpoint must start with its own backfill, not the migrated legacy ID")
}

func TestRelayManualAgmsgInstallFirstReadBackfillsBacklog(t *testing.T) {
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
	require.Equal(t, 1, endpoint.presenceProbeCount(), "the first poll should confirm absence exactly once")

	installRelayFixtureAgmsg(t, endpoint.home, 3000)
	for i := 1; i <= 250; i++ {
		seedRelayFixtureRow(t, endpoint.home, fmt.Sprintf("3%03d", i), "worker", "orch@local",
			fmt.Sprintf("manual-install-backlog-%03d", i))
	}

	require.Eventually(t, func() bool {
		_ = relay.Poll(context.Background())
		return relayFixtureHasBodyCount(fixture.localHome, "manual-install-backlog-001", 1) &&
			relayFixtureHasBodyCount(fixture.localHome, "manual-install-backlog-250", 1)
	}, 10*time.Second, 20*time.Millisecond,
		"a host with no cursor must use the cold-start backfill window when manual installation first appears")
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
		return relayFixtureHasBodyCount(fixture.localHome, "manual-install-delivered", 1)
	}, time.Second, 10*time.Millisecond, "a manually installed agmsg must be rediscovered without restarting panemux")
	require.Equal(t, firstProbeCount+1, endpoint.presenceProbeCount(),
		"rediscovery should use one bounded retry probe, not probe on every relay poll")
}
