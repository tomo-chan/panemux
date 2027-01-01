package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agmsg"
	"panemux/internal/api"
	"panemux/internal/cachedir"
	"panemux/internal/config"
	"panemux/internal/homedir"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
	"panemux/internal/relay"
	"panemux/internal/server"
	"panemux/internal/session"
)

const (
	sshdRelayHostKey = "e2e"
	sshdRelayTeam    = "relaye2e"
	sshdLocalReader  = "local-reader"
	sshdLocalSender  = "local-sender"
	sshdRemoteReader = "remote-reader"
	sshdRemoteSender = "remote-sender"

	sshdRelaySetupTimeout      = 120 * time.Second
	sshdRelayAcceptanceTimeout = 100 * time.Second
)

// sshdRelayConfigFromEnv is the disposable OpenSSH container endpoint started
// by scripts/test-sshd.sh. The test skips without it so the ordinary suite
// stays hermetic.
func sshdRelayConfigFromEnv(t *testing.T) session.SSHConfig {
	t.Helper()
	addr := os.Getenv("PANEMUX_SSHD_ADDR")
	if addr == "" {
		t.Skip("needs the sshd container that `make test-sshd` starts")
	}
	name, portText, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	return session.SSHConfig{
		Host: name, Port: port, User: os.Getenv("PANEMUX_SSHD_USER"),
		KeyFile: os.Getenv("PANEMUX_SSHD_KEY"), KnownHostsFile: os.Getenv("PANEMUX_SSHD_KNOWN_HOSTS"),
	}
}

// sshdOperatorPool is the test's operator-side connection to the container.
// It is deliberately separate from the product handler's pool: remote sends,
// history reads, and the agent stop/start below are operator actions and test
// oracles, not a relay data path inside panemux.
func sshdOperatorPool(t *testing.T, cfg session.SSHConfig) *hostexec.Pool {
	t.Helper()
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{sshdRelayHostKey} },
		Dial: func(string) (hostexec.Conn, error) {
			return session.DialCommandConn(cfg) //nolint:wrapcheck // test dialer
		},
	})
	t.Cleanup(pool.Close)
	return pool
}

type sshdRelayFixture struct {
	t              *testing.T
	cfg            *config.Config
	handler        *api.Handler
	operator       *hostexec.Pool
	remote         host.Host
	localTransport agmsg.LocalRelayTransport
	home           string
	stateHome      string
	testRoot       string
}

func prepareSSHDRelayGoCacheEnvironment(t *testing.T, cacheRoot string) string {
	t.Helper()
	tmpRoot := filepath.Join(filepath.Dir(cacheRoot), "tmp")
	require.NoError(t, os.MkdirAll(tmpRoot, 0o700))
	t.Setenv("GOTMPDIR", tmpRoot)
	testRoot := t.TempDir()

	goPath := filepath.Join(testRoot, "go")
	t.Setenv("GOPATH", goPath)
	t.Setenv("GOMODCACHE", filepath.Join(goPath, "pkg", "mod"))
	goFlagsWithWritableModuleCache := os.Getenv("GOFLAGS")
	if goFlagsWithWritableModuleCache != "" {
		goFlagsWithWritableModuleCache += " "
	}
	t.Setenv("GOFLAGS", goFlagsWithWritableModuleCache+"-modcacherw")
	return testRoot
}

// newSSHDRelayFixture builds the product composition and synthetic local
// state. Mutable HOME, state, and project directories live in t.TempDir so
// Go's test cleanup owns them; only the pinned-source git cache is stable
// across runs beneath the worktree's ignored .cache.
func newSSHDRelayFixture(t *testing.T) (*sshdRelayFixture, context.Context) {
	t.Helper()
	sshConfig := sshdRelayConfigFromEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), sshdRelaySetupTimeout)
	t.Cleanup(cancel)

	// hostagent.Source's development-binary seam locates go.mod from the
	// process working directory, so build it from the repository root.
	repoRoot, err := filepath.Abs("../..")
	require.NoError(t, err)
	t.Chdir(repoRoot)
	cacheRoot := filepath.Join(repoRoot, ".cache", "relay-sshd")
	require.NoError(t, os.MkdirAll(cacheRoot, 0o700))
	testRoot := prepareSSHDRelayGoCacheEnvironment(t, cacheRoot)
	home := filepath.Join(testRoot, "home")
	stateHome := filepath.Join(testRoot, "xdg-state")
	runtimeDir := filepath.Join(testRoot, "xdg-runtime")
	for _, dir := range []string{home, stateHome, runtimeDir} {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}
	cache := filepath.Join(cacheRoot, "agmsg-cache")
	homedir.SetForTest(t, home)
	cachedir.SetForTest(t, cache)
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(cache, "xdg"))
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)

	cfg := config.Default()
	cfg.Relay.Enabled = true
	cfg.Relay.Team = sshdRelayTeam
	cfg.SSHConnections = map[string]config.SSHConnection{
		sshdRelayHostKey: {
			Host: sshConfig.Host, Port: sshConfig.Port, User: sshConfig.User,
			KeyFile: sshConfig.KeyFile, KnownHostsFile: sshConfig.KnownHostsFile,
		},
	}
	handler := server.ComposeAPIHandler(cfg, session.NewManager())
	t.Cleanup(handler.Close)
	homeCopy := home
	return &sshdRelayFixture{
		t: t, cfg: cfg, handler: handler, operator: sshdOperatorPool(t, sshConfig),
		remote: host.Host(sshdRelayHostKey), home: home, stateHome: stateHome, testRoot: testRoot,
		localTransport: agmsg.LocalRelayTransport{Home: func() (string, error) { return homeCopy, nil }},
	}, ctx
}

// installTools uses the same host-tools path the product exposes. The local
// install lands in the synthetic HOME; the remote one lands in the disposable
// container user's HOME.
func (f *sshdRelayFixture) installTools(ctx context.Context) {
	f.t.Helper()
	for _, target := range []host.Host{host.Local, f.remote} {
		state, installErr := f.handler.HostTools().Install(ctx, hosttools.AgmsgTool, target)
		require.NoError(f.t, installErr, "install agmsg on %q", target.HostID())
		require.Equal(f.t, hosttools.Installed, state.Status, "install agmsg on %q", target.HostID())
	}
	agentState, err := f.handler.HostTools().Install(ctx, hosttools.AgentTool, f.remote)
	require.NoError(f.t, err)
	require.Equal(f.t, hosttools.Installed, agentState.Status)
}

func (f *sshdRelayFixture) joinMembers(ctx context.Context) {
	f.t.Helper()
	const remoteProject = "/home/agent/panemux-relay-e2e"
	localProject := filepath.Join(f.testRoot, "local-project")
	require.NoError(f.t, os.MkdirAll(localProject, 0o700))
	out, err := f.operator.Run(ctx, f.remote, `mkdir -p -- "$1"`, remoteProject)
	require.NoError(f.t, err, string(out))
	runAgmsgJoin(ctx, f.t, f.handler.HostExecution(), host.Local,
		sshdRelayTeam, sshdLocalReader, "claude-code", localProject, "--force")
	runAgmsgJoin(ctx, f.t, f.operator, f.remote,
		sshdRelayTeam, sshdRemoteReader, "claude-code", remoteProject, "--force")
}

func (f *sshdRelayFixture) startRelay(ctx context.Context) func() {
	f.t.Helper()
	// Start the remote agent through a product roster RPC before composing the
	// supervised stream. This keeps the first stream attempt deterministic; the
	// stream itself is still the product path used by panemux.
	require.Eventually(f.t, func() bool {
		members, err := f.handler.RelayRoster(ctx, f.remote, sshdRelayTeam)
		return err == nil && slices.Contains(members, sshdRemoteReader)
	}, 20*time.Second, 100*time.Millisecond, "the remote agent never served its agmsg roster")

	service := setupRelay(
		f.cfg,
		f.handler.HostExecution(),
		f.handler.HostTools(),
		f.handler.WriteRelayMessage,
		f.handler.RelayRoster,
		f.handler.RelayStream,
		f.handler.ReadRelayConfig,
	)
	require.NotNil(f.t, service)
	runCtx, stopRelay := context.WithCancel(context.Background())
	relayDone := make(chan struct{})
	go func() {
		service.Run(runCtx)
		close(relayDone)
	}()

	// Both first-ever Publishers initialize at the newest row by design. Wait
	// for those cursors before sending acceptance rows, or those rows would be
	// part of the initial position rather than traffic to relay.
	localCursor := filepath.Join(f.stateHome, "panemux", "server", "relay-outbox.json")
	require.Eventually(f.t, func() bool {
		_, err := os.Stat(localCursor)
		return err == nil
	}, 20*time.Second, 100*time.Millisecond, "the local publisher never initialized its relay cursor")
	waitForRemoteAgentCursor(ctx, f.t, f.operator)

	return func() {
		stopRelay()
		select {
		case <-relayDone:
		case <-time.After(5 * time.Second):
			f.t.Error("relay service did not stop")
		}
	}
}

func (f *sshdRelayFixture) sendRemote(ctx context.Context, body string) {
	f.t.Helper()
	sendAgmsg(ctx, f.t, f.operator, f.remote,
		sshdRelayTeam, sshdRemoteSender, sshdLocalReader+"@local", body)
}

func (f *sshdRelayFixture) sendLocal(ctx context.Context, body string) {
	f.t.Helper()
	sendAgmsg(ctx, f.t, f.handler.HostExecution(), host.Local,
		sshdRelayTeam, sshdLocalSender, sshdRemoteReader+"@ssh:"+sshdRelayHostKey, body)
}

func (f *sshdRelayFixture) stopOrStartAgent(ctx context.Context, operation string) {
	f.t.Helper()
	require.True(f.t, operation == "start" || operation == "stop")
	script := `bin="$HOME/.local/lib/panemux/panemux-agent"
if [ ! -x "$bin" ]; then echo 'panemux-agent is not installed' >&2; exit 1; fi
exec "$bin" ` + operation
	out, err := f.operator.Run(ctx, f.remote, script)
	require.NoError(f.t, err, "agent %s: %s", operation, out)
}

func (f *sshdRelayFixture) restartAgentWithRewoundCursor(
	ctx context.Context, cursor, downtimeRemoteBody, downtimeLocalBody string,
) {
	f.t.Helper()
	f.stopOrStartAgent(ctx, "stop")
	restoreRemoteAgentCursor(ctx, f.t, f.operator, cursor)
	f.sendRemote(ctx, downtimeRemoteBody)
	f.sendLocal(ctx, downtimeLocalBody)
	f.stopOrStartAgent(ctx, "start")
}

func (f *sshdRelayFixture) assertLocalExactlyOnce(ctx context.Context, bodies ...string) {
	f.t.Helper()
	for _, body := range bodies {
		count, row, err := countLocalBody(ctx, f.localTransport, sshdRelayTeam, body)
		require.NoError(f.t, err)
		assert.Equal(f.t, 1, count, "local history must contain %q exactly once", body)
		assert.Equal(f.t, sshdRemoteSender+"@ssh:"+sshdRelayHostKey, row.From)
		assert.Equal(f.t, sshdLocalReader, row.To)
	}
}

func (f *sshdRelayFixture) assertRemoteExactlyOnce(ctx context.Context, bodies ...string) {
	f.t.Helper()
	for _, body := range bodies {
		count, row, err := countRemoteBody(ctx, f.operator, sshdRelayTeam, body)
		require.NoError(f.t, err)
		assert.Equal(f.t, 1, count, "remote history must contain %q exactly once", body)
		assert.Equal(f.t, sshdLocalSender+"@local", row.From)
		assert.Equal(f.t, sshdRemoteReader, row.To)
	}
}

func runAgmsgJoin(
	ctx context.Context, t *testing.T, execution host.Executor, target host.Host, args ...string,
) {
	t.Helper()
	out, err := execution.Run(ctx, target,
		`exec "$HOME/.agents/skills/agmsg/scripts/join.sh" "$@"`, args...)
	require.NoError(t, err, "join %v: %s", args, out)
}

func sendAgmsg(
	ctx context.Context, t *testing.T, execution host.Executor, target host.Host,
	team, from, to, body string,
) {
	t.Helper()
	out, err := execution.Run(ctx, target,
		`exec "$HOME/.agents/skills/agmsg/scripts/send.sh" "$@"`,
		team, from, to, body, "--force")
	require.NoError(t, err, "send %q: %s", body, out)
}

type sshdAgmsgRow struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Team string `json:"team"`
	From string `json:"from"`
	To   string `json:"to"`
	Body string `json:"body"`
}

func remoteAgmsgRows(
	ctx context.Context, execution host.Executor, team string,
) ([]sshdAgmsgRow, error) {
	out, err := execution.Run(ctx, host.Host(sshdRelayHostKey),
		`exec "$HOME/.agents/skills/agmsg/scripts/api.sh" get teams "$1" messages --limit "$2"`,
		team, "200")
	if err != nil {
		return nil, fmt.Errorf("read remote agmsg history: %w: %s", err, strings.TrimSpace(string(out)))
	}
	var rows []sshdAgmsgRow
	for line := range strings.Lines(string(out)) {
		if !strings.HasPrefix(line, "{") {
			continue // the container's rc banner is stdout noise before api.sh's JSONL
		}
		var row sshdAgmsgRow
		if err := json.Unmarshal([]byte(line), &row); err == nil && row.Type == "message_sent" {
			rows = append(rows, row)
		}
	}
	return rows, nil
}

func relayRowsWithBody(rows []relay.HistoryRow, body string) []relay.HistoryRow {
	var matches []relay.HistoryRow
	for _, row := range rows {
		if row.Body == body {
			matches = append(matches, row)
		}
	}
	return matches
}

func remoteRowsWithBody(rows []sshdAgmsgRow, body string) []sshdAgmsgRow {
	var matches []sshdAgmsgRow
	for _, row := range rows {
		if row.Body == body {
			matches = append(matches, row)
		}
	}
	return matches
}

func countLocalBody(
	ctx context.Context, transport agmsg.LocalRelayTransport, team, body string,
) (int, relay.HistoryRow, error) {
	rows, err := transport.Messages(ctx, team, "", 200)
	if err != nil {
		return 0, relay.HistoryRow{}, err
	}
	matches := relayRowsWithBody(rows, body)
	if len(matches) == 0 {
		return 0, relay.HistoryRow{}, nil
	}
	return len(matches), matches[0], nil
}

func countRemoteBody(
	ctx context.Context, execution host.Executor, team, body string,
) (int, sshdAgmsgRow, error) {
	rows, err := remoteAgmsgRows(ctx, execution, team)
	if err != nil {
		return 0, sshdAgmsgRow{}, err
	}
	matches := remoteRowsWithBody(rows, body)
	if len(matches) == 0 {
		return 0, sshdAgmsgRow{}, nil
	}
	return len(matches), matches[0], nil
}

func waitForLocalRow(
	ctx context.Context, t *testing.T, transport agmsg.LocalRelayTransport, body string,
) relay.HistoryRow {
	t.Helper()
	var row relay.HistoryRow
	require.Eventually(t, func() bool {
		count, found, err := countLocalBody(ctx, transport, sshdRelayTeam, body)
		if err == nil && count == 1 {
			row = found
			return true
		}
		return false
	}, 20*time.Second, 100*time.Millisecond, "local agmsg never received %q exactly once", body)
	return row
}

func waitForRemoteRow(
	ctx context.Context, t *testing.T, execution host.Executor, body string,
) sshdAgmsgRow {
	t.Helper()
	var row sshdAgmsgRow
	require.Eventually(t, func() bool {
		count, found, err := countRemoteBody(ctx, execution, sshdRelayTeam, body)
		if err == nil && count == 1 {
			row = found
			return true
		}
		return false
	}, 20*time.Second, 100*time.Millisecond, "remote agmsg never received %q exactly once", body)
	return row
}

const sshdRemoteCursorStateScript = `if [ -n "${XDG_STATE_HOME:-}" ]; then
	base=$XDG_STATE_HOME
else
	base=$HOME/.local/state
fi
path="$base/panemux/agent/relay-outbox.json"
`

func waitForRemoteAgentCursor(ctx context.Context, t *testing.T, execution host.Executor) {
	t.Helper()
	const script = sshdRemoteCursorStateScript + `exec test -f "$path"`
	require.Eventually(t, func() bool {
		_, err := execution.Run(ctx, host.Host(sshdRelayHostKey), script)
		return err == nil
	}, 20*time.Second, 100*time.Millisecond, "the remote agent never initialized its relay cursor")
}

func markedOutputLine(output, begin, end string) (string, bool) {
	lines := strings.Split(output, "\n")
	for i, line := range lines {
		if line != begin {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			if lines[j] == end {
				return strings.Join(lines[i+1:j], "\n"), true
			}
		}
	}
	return "", false
}

func readRemoteAgentCursor(
	ctx context.Context, execution host.Executor,
) (string, error) {
	const script = sshdRemoteCursorStateScript + `printf 'PANEMUX_CURSOR_BEGIN\n'
cat "$path"
printf '\nPANEMUX_CURSOR_END\n'
`
	out, err := execution.Run(ctx, host.Host(sshdRelayHostKey), script)
	if err != nil {
		return "", fmt.Errorf("read remote relay cursor: %w: %s", err, strings.TrimSpace(string(out)))
	}
	cursor, ok := markedOutputLine(string(out), "PANEMUX_CURSOR_BEGIN", "PANEMUX_CURSOR_END")
	if !ok || cursor == "" {
		return "", fmt.Errorf("remote relay cursor markers absent from %q", string(out))
	}
	var snapshot relay.CursorSnapshot
	if err := json.Unmarshal([]byte(cursor), &snapshot); err != nil {
		return "", fmt.Errorf("parse remote relay cursor: %w", err)
	}
	if snapshot.Team != sshdRelayTeam {
		return "", fmt.Errorf("remote relay cursor team %q", snapshot.Team)
	}
	if snapshot.EmptyHistory {
		if snapshot.RowID != "" || snapshot.RowHash != "" {
			return "", errors.New("remote relay empty-history cursor carries a row position")
		}
	} else if snapshot.RowID == "" || snapshot.RowHash == "" {
		return "", errors.New("remote relay cursor is structurally incomplete")
	}
	return cursor, nil
}

func captureRemoteAgentCursor(ctx context.Context, t *testing.T, execution host.Executor) string {
	t.Helper()
	cursor, err := readRemoteAgentCursor(ctx, execution)
	require.NoError(t, err)
	return cursor
}

func restoreRemoteAgentCursor(ctx context.Context, t *testing.T, execution host.Executor, cursor string) {
	t.Helper()
	const script = sshdRemoteCursorStateScript + `tmp="$path.panemux-test-restore"
umask 077
printf '%s' "$1" > "$tmp"
chmod 600 "$tmp"
mv -f "$tmp" "$path"
`
	out, err := execution.Run(ctx, host.Host(sshdRelayHostKey), script, cursor)
	require.NoError(t, err, "restore remote relay cursor: %s", out)
	restored, err := readRemoteAgentCursor(ctx, execution)
	require.NoError(t, err)
	require.Equal(t, cursor, restored, "the rewound remote relay cursor must persist before the agent starts")
}

func waitForLocalWrittenRecord(t *testing.T, stateHome, body string) {
	t.Helper()
	canonical := relay.CanonicalBody(body)
	bodySum := sha256.Sum256([]byte(canonical))
	digest := hex.EncodeToString(bodySum[:])
	path := filepath.Join(stateHome, "panemux", "server", "relay-writes.json")
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		var state relay.WriteLogState
		if err := json.Unmarshal(data, &state); err != nil {
			return false
		}
		source := state.Sources["ssh:"+sshdRelayHostKey][sshdRelayTeam]
		if source == nil {
			return false
		}
		for _, written := range source.Written {
			if written.Team != sshdRelayTeam || written.From != sshdRemoteSender+"@ssh:"+sshdRelayHostKey ||
				written.To != sshdLocalReader {

				continue
			}
			if written.BodySHA256 == digest && written.BodyLength == len(canonical) {
				return true
			}
		}
		return false
	}, 20*time.Second, 100*time.Millisecond, "the local sink never recorded %q as a completed write", body)
}

// TestSSHDRelayDeliversBothDirectionsAcrossAgentRestart is the end-to-end
// relay acceptance test: real pinned agmsg installs on both sides, a real
// cross-built panemux-agent behind real OpenSSH streamlocal forwarding, the
// product Router composition on the panemux host, and real agmsg stores as
// the oracle. The container and keys are disposable fixtures of
// scripts/test-sshd.sh.
func TestSSHDRelayDeliversBothDirectionsAcrossAgentRestart(t *testing.T) {
	fixture, setupCtx := newSSHDRelayFixture(t)
	fixture.installTools(setupCtx)
	fixture.joinMembers(setupCtx)
	stopRelay := fixture.startRelay(setupCtx)
	defer stopRelay()

	ctx, cancelAcceptance := context.WithTimeout(context.Background(), sshdRelayAcceptanceTimeout)
	defer cancelAcceptance()

	prefix := fmt.Sprintf("sshd-relay-%d", time.Now().UnixNano())
	bodyA := prefix + "-remote-to-local"
	bodyB := prefix + "-local-to-remote"

	// (a) A row sent on the SSH host reaches its local destination once, with
	// its sender namespaced by the host panemux connected to. Capture the
	// pre-delivery cursor first: rewinding it below deterministically turns the
	// restart into the crash shape where the destination write completed but the
	// source position did not.
	preACursor := captureRemoteAgentCursor(ctx, t, fixture.operator)
	fixture.sendRemote(ctx, bodyA)
	rowA := waitForLocalRow(ctx, t, fixture.localTransport, bodyA)
	assert.Equal(t, sshdRemoteSender+"@ssh:"+sshdRelayHostKey, rowA.From)
	assert.Equal(t, sshdLocalReader, rowA.To)
	waitForLocalWrittenRecord(t, fixture.stateHome, bodyA)

	// (b) A row sent locally to the SSH host reaches that host once, with the
	// local sender qualified so the remote recipient can reply verbatim.
	fixture.sendLocal(ctx, bodyB)
	rowB := waitForRemoteRow(ctx, t, fixture.operator, bodyB)
	assert.Equal(t, sshdLocalSender+"@local", rowB.From)
	assert.Equal(t, sshdRemoteReader, rowB.To)

	// (c) Stop the remote agent, rewind its publisher cursor to the pre-A
	// position while no publisher can overwrite it, and write one row in each
	// direction while it is down. Starting it again must replay A into the
	// local Sink without a second visible copy, while the downtime rows still
	// arrive once.
	bodyC := prefix + "-restart-remote-to-local"
	bodyD := prefix + "-restart-local-to-remote"
	fixture.restartAgentWithRewoundCursor(ctx, preACursor, bodyC, bodyD)

	rowC := waitForLocalRow(ctx, t, fixture.localTransport, bodyC)
	assert.Equal(t, sshdRemoteSender+"@ssh:"+sshdRelayHostKey, rowC.From)
	assert.Equal(t, sshdLocalReader, rowC.To)
	rowD := waitForRemoteRow(ctx, t, fixture.operator, bodyD)
	assert.Equal(t, sshdLocalSender+"@local", rowD.From)
	assert.Equal(t, sshdRemoteReader, rowD.To)

	// A post-restart pair is the quiescence signal: relay streams are ordered,
	// so once these rows have crossed in both directions every replayed older
	// row has either been written exactly once or terminally suppressed. That
	// avoids a fixed sleep while still proving that the supervised stream
	// reconnected after the manual start.
	bodyE := prefix + "-postrestart-remote-to-local"
	bodyF := prefix + "-postrestart-local-to-remote"
	fixture.sendRemote(ctx, bodyE)
	fixture.sendLocal(ctx, bodyF)
	waitForLocalRow(ctx, t, fixture.localTransport, bodyE)
	waitForRemoteRow(ctx, t, fixture.operator, bodyF)

	fixture.assertLocalExactlyOnce(ctx, bodyA, bodyC, bodyE)
	fixture.assertRemoteExactlyOnce(ctx, bodyB, bodyD, bodyF)
}
