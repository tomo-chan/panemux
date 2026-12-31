package agmsg

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/board"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
	"panemux/internal/relay"
	"panemux/internal/session"
)

// sshdPoolFromEnv dials the container `make test-sshd` starts
// (scripts/test-sshd.sh). Without it the test is skipped.
func sshdPoolFromEnv(t *testing.T) *hostexec.Pool {
	t.Helper()
	addr := os.Getenv("PANEMUX_SSHD_ADDR")
	if addr == "" {
		t.Skip("needs the sshd container that `make test-sshd` starts")
	}
	name, portText, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	cfg := session.SSHConfig{
		Host: name, Port: port, User: os.Getenv("PANEMUX_SSHD_USER"),
		KeyFile: os.Getenv("PANEMUX_SSHD_KEY"), KnownHostsFile: os.Getenv("PANEMUX_SSHD_KNOWN_HOSTS"),
	}
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"remote"} },
		Dial: func(string) (hostexec.Conn, error) {
			return session.DialCommandConn(cfg) //nolint:wrapcheck // test dialer
		},
	})
	t.Cleanup(pool.Close)
	return pool
}

// A real sshd runs each request through a non-login bash whose ~/.bashrc
// prints first, under dash as /bin/sh, with node only on the login PATH.
func TestSSHDInstallsAndUpdatesAgmsgOverARealExecChannel(t *testing.T) {
	pool := sshdPoolFromEnv(t)
	ctx := context.Background()
	archive := installerFixture(t, loginNodeInstaller)
	tool := NewTool(ToolOptions{Execution: pool, Input: pool,
		Archive: func(context.Context) ([]byte, error) { return archive, nil }})

	out, err := pool.Run(ctx, "remote", `rm -rf "$HOME/.agents"; command -v node || echo no-node`)
	require.NoError(t, err)
	require.Contains(t, string(out), "rc banner", "Debian's ~/.bashrc must emit its banner before the command")
	require.Contains(t, string(out), "no-node", "the exec channel's PATH must lack node")

	require.NoError(t, hosttools.CheckPrerequisites(ctx, tool.Prerequisites("remote")))
	require.Equal(t, hosttools.Missing, tool.Check(ctx, "remote").Status)
	state, err := tool.Install(ctx, "remote")
	require.NoError(t, err)
	require.Equal(t, hosttools.Installed, state.Status)

	_, err = pool.Run(ctx, "remote", `printf '1.0.0\n' > "$HOME/.agents/skills/agmsg/VERSION"`)
	require.NoError(t, err)
	state, err = tool.Update(ctx, "remote")
	require.NoError(t, err)
	require.Equal(t, hosttools.Installed, state.Status)
	require.Equal(t, TestedAgmsgVersion, state.Version)

	bound := host.Bind(pool, "remote")
	resolvedPath, err := ResolveRemoteAgmsgPath(ctx, bound, "~/.agents/skills/agmsg")
	require.NoError(t, err, "remote $HOME probe must ignore ~/.bashrc banners")
	require.Equal(t, "/home/agent/.agents/skills/agmsg", resolvedPath)
	present, err := RemoteAgmsgPresent(ctx, bound, resolvedPath)
	require.NoError(t, err)
	require.True(t, present, "presence probe must ignore ~/.bashrc banners")
	ver, err := RemoteAgmsgVersion(ctx, bound, resolvedPath)
	require.NoError(t, err)
	require.Equal(t, TestedAgmsgVersion, ver, "version probe must ignore ~/.bashrc banners")

	client := NewRemoteAgmsgClient("remote", resolvedPath, bound)
	_, err = client.Since(ctx, "team", "", 10)
	require.NoError(t, err, "the relay finds node through the login PATH")
}

const sshdRelayInstaller = `set -eu
mkdir -p "$HOME/.agents/skills/agmsg/scripts"
cat > "$HOME/.agents/skills/agmsg/scripts/api.sh" <<'PANEMUX_API'
#!/bin/sh
set -eu
STORE="$(dirname "$0")/../messages.jsonl"
[ -f "$STORE" ] || exit 0
cat "$STORE"
PANEMUX_API
cat > "$HOME/.agents/skills/agmsg/scripts/send.sh" <<'PANEMUX_SEND'
#!/bin/sh
set -eu
team="$1"
from="$2"
to="$3"
shift 3
case "${1:-}" in
    --body)
        [ "${2:-}" = - ] || exit 2
        body="$(cat)"
        ;;
    --*) exit 2 ;;
    *) body="${1:-}" ;;
esac
STORE_DIR="$(dirname "$0")/.."
STORE="$STORE_DIR/messages.jsonl"
ID_FILE="$STORE_DIR/next_id"
id="$(cat "$ID_FILE")"
printf '%s\n' "$((id + 1))" > "$ID_FILE"
escaped_body="$(printf '%s' "$body" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g')"
printf '{"type":"message_sent","id":"%s","team":"%s","from":"%s","to":"%s","body":"%s","at":"%s"}\n' \
    "$id" "$team" "$from" "$to" "$escaped_body" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >> "$STORE"
PANEMUX_SEND
chmod +x "$HOME/.agents/skills/agmsg/scripts/api.sh" "$HOME/.agents/skills/agmsg/scripts/send.sh"
printf '1000\n' > "$HOME/.agents/skills/agmsg/next_id"
printf '%s\n' '` + TestedAgmsgVersion + `' > "$HOME/.agents/skills/agmsg/VERSION"
printf 'owned\n' > "$HOME/.agents/skills/agmsg/.agmsg"
`

func writeSSHDRelayFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	scripts := filepath.Join(root, "scripts")
	require.NoError(t, os.Mkdir(scripts, 0o700))
	for _, name := range []string{"api.sh", "send.sh"} {
		source, err := os.ReadFile(filepath.Join("..", "..", "frontend", "e2e", "fixtures", "agmsg", "scripts", name))
		require.NoError(t, err)
		//nolint:gosec // executable repository fixture in a test-owned directory
		require.NoError(t, os.WriteFile(filepath.Join(scripts, name), source, 0o700))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "next_id"), []byte("1000\n"), 0o600))
	return root
}

func installSSHDRelayAgmsg(t *testing.T, pool *hostexec.Pool) string {
	t.Helper()
	ctx := context.Background()
	_, err := pool.Run(ctx, "remote", `if [ -d "$HOME/.agents" ]; then mv "$HOME/.agents" "$HOME/.agents.old-relay"; fi`)
	require.NoError(t, err)
	archive := installerFixture(t, sshdRelayInstaller)
	tool := NewTool(ToolOptions{Execution: pool, Input: pool,
		Archive: func(context.Context) ([]byte, error) { return archive, nil }})
	state, err := tool.Install(ctx, "remote")
	require.NoError(t, err)
	require.Equal(t, hosttools.Installed, state.Status)

	resolvedPath, err := ResolveRemoteAgmsgPath(ctx, host.Bind(pool, "remote"), "~/.agents/skills/agmsg")
	require.NoError(t, err)
	return resolvedPath
}

// sshdSinkTransport is the test harness's stand-in for the host agent's
// in-process write path: production delivers to a remote sink through the
// agent's write RPC, and the agent executes its local agmsg exactly the way
// this transport does through the exec channel. The body travels as base64
// inside a fixed wrapper because host.Runner carries no stdin.
type sshdSinkTransport struct {
	runner host.Runner
	root   string
}

const sshdSendWrapper = `send="$1"; team="$2"; from="$3"; to="$4"; ` +
	`body=$(printf '%s' "$5" | base64 -d) && printf '%s' "$body" | "$send" "$team" "$from" "$to" --body - --force`

func (t sshdSinkTransport) Send(ctx context.Context, team, from, to, body string) error {
	encoded := base64.StdEncoding.EncodeToString([]byte(body))
	_, err := t.runner.Run(ctx, agmsgExecArguments,
		"sh", "-c", sshdSendWrapper, "test-send", t.root+"/scripts/send.sh", team, from, to, encoded)
	return err //nolint:wrapcheck // test transport
}

func (t sshdSinkTransport) Messages(ctx context.Context, team, beforeID string, limit int) ([]relay.HistoryRow, error) {
	args := []string{t.root + "/scripts/api.sh", "get", "teams", team, "messages", "--limit", strconv.Itoa(limit)}
	if beforeID != "" {
		args = append(args, "--before-id", beforeID)
	}
	out, err := t.runner.Run(ctx, agmsgExecArguments, args...)
	if err != nil {
		return nil, fmt.Errorf("read sink history: %w", err)
	}
	rows := parseAgmsgMessageRows(out, "")
	result := make([]relay.HistoryRow, 0, len(rows))
	for _, row := range rows {
		result = append(result, relay.HistoryRow{ID: row.ID, Team: row.Team, From: row.From, To: row.To, Body: row.Body})
	}
	return result, nil
}

// sshdRelayClient composes the read client with the sink the destination
// host's agent would own, mirroring the production composite in cmd/panemux.
type sshdRelayClient struct {
	*RemoteAgmsgClient
	sink *relay.Sink
}

func (c sshdRelayClient) WriteMessage(ctx context.Context, write relay.Write) error {
	return c.sink.Write(ctx, write) //nolint:wrapcheck // test composite seam
}

func newSSHDTestClient(t *testing.T, id, root string, runner host.Runner) sshdRelayClient {
	t.Helper()
	sink, err := relay.NewFileSink(
		filepath.Join(t.TempDir(), "relay-writes.json"), sshdSinkTransport{runner: runner, root: root})
	require.NoError(t, err)
	return sshdRelayClient{RemoteAgmsgClient: NewRemoteAgmsgClient(id, root, runner), sink: sink}
}

// The messaging component's end-to-end contract uses no HTTP or WebSocket
// client: two script adapters, one local and one on real sshd, and the real
// relay between them.
func TestSSHDRelayDeliversAcrossHostsWithoutDuplicates(t *testing.T) {
	pool := sshdPoolFromEnv(t)
	ctx := context.Background()
	resolvedPath := installSSHDRelayAgmsg(t, pool)

	boundRemote := host.Bind(pool, "remote")
	remoteID := host.Host("remote").BoardID()
	remoteClient := newSSHDTestClient(t, remoteID, resolvedPath, boundRemote)

	localPool := hostexec.New(hostexec.Options{})
	t.Cleanup(localPool.Close)
	localRoot := writeSSHDRelayFixture(t)
	boundLocal := host.Bind(localPool, host.Local)
	localClient := newSSHDTestClient(t, host.Local.BoardID(), localRoot, boundLocal)
	localSeeder := sshdSinkTransport{runner: boundLocal, root: localRoot}
	remoteSeeder := sshdSinkTransport{runner: boundRemote, root: resolvedPath}

	const team = "panemux-relay"
	relay := board.NewRelay(board.RelayConfig{Team: team, Limit: 100, BackfillLimit: 1000,
		Clients:   map[string]board.MessageClient{"local": localClient, remoteID: remoteClient},
		PaneHosts: map[string]string{"local-worker": "local", "remote-worker": remoteID}})

	require.NoError(t, localSeeder.Send(ctx, team, "local-worker", "remote-worker", "hello remote"))
	require.NoError(t, relay.Poll(ctx))
	remoteRows, err := remoteClient.Since(ctx, team, "", 100)
	require.NoError(t, err)
	require.Len(t, remoteRows, 1)
	require.Equal(t, "local-worker@local", remoteRows[0].From)
	require.Equal(t, "remote-worker", remoteRows[0].To)
	require.Equal(t, "hello remote", remoteRows[0].Body)

	verifySSHDRelayReply(ctx, t, relay, remoteSeeder, localClient, remoteClient, team, remoteID)
}

// verifySSHDRelayReply seeds the remote reply, then proves steady-state
// polling duplicates neither the original nor the reply in either store.
func verifySSHDRelayReply(
	ctx context.Context, t *testing.T, relay *board.Relay, remoteSeeder sshdSinkTransport,
	localClient, remoteClient sshdRelayClient, team, remoteID string,
) {
	t.Helper()
	require.NoError(t, remoteSeeder.Send(ctx, team, "remote-worker", "local-worker@local", "reply local"))
	require.NoError(t, relay.Poll(ctx))
	localRows, err := localClient.Since(ctx, team, "", 100)
	require.NoError(t, err)
	require.Len(t, localRows, 2)
	require.Equal(t, "hello remote", localRows[0].Body)
	require.Equal(t, "remote-worker@"+remoteID, localRows[1].From)
	require.Equal(t, "local-worker", localRows[1].To)
	require.Equal(t, "reply local", localRows[1].Body)

	for range 2 {
		require.NoError(t, relay.Poll(ctx))
	}
	localRows, err = localClient.Since(ctx, team, "", 100)
	require.NoError(t, err)
	require.Len(t, localRows, 2, "steady-state polling must not duplicate the original or the reply")
	remoteRows, err := remoteClient.Since(ctx, team, "", 100)
	require.NoError(t, err)
	require.Len(t, remoteRows, 2,
		"the remote reply belongs in its source store; the forwarded copy must not be relayed back or duplicated")
	require.Equal(t, "hello remote", remoteRows[0].Body)
	require.Equal(t, "reply local", remoteRows[1].Body)
}

func TestSSHDReportsStderrOfAFailedCommand(t *testing.T) {
	pool := sshdPoolFromEnv(t)
	_, err := pool.Run(context.Background(), "remote", "echo 'diagnostic on stderr' >&2; exit 3")
	require.ErrorContains(t, err, "diagnostic on stderr")
	require.ErrorContains(t, err, "status 3")
}
