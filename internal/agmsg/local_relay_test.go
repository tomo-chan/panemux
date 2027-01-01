package agmsg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/relay"
)

// installLocalRelayFixture copies the pinned agmsg script stand-ins into the
// operator-install layout beneath a synthetic home and returns that home.
func installLocalRelayFixture(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	root := filepath.Join(home, ".agents", "skills", "agmsg")
	scripts := filepath.Join(root, "scripts")
	require.NoError(t, os.MkdirAll(scripts, 0700))
	for _, name := range []string{"api.sh", "send.sh"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "frontend", "e2e", "fixtures", "agmsg", "scripts", name))
		require.NoError(t, err)
		//nolint:gosec // test-owned executable fixture script
		require.NoError(t, os.WriteFile(filepath.Join(scripts, name), data, 0700))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "next_id"), []byte("100\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "messages.jsonl"), nil, 0600))
	return home
}

func fixtureHomeTransport(home string) LocalRelayTransport {
	return LocalRelayTransport{Home: func() (string, error) { return home, nil }}
}

func writeHomeScript(t *testing.T, home, name, body string) {
	t.Helper()
	path := filepath.Join(home, ".agents", "skills", "agmsg", "scripts", name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	//nolint:gosec // test-owned executable fixture script
	require.NoError(t, os.WriteFile(path, []byte(body), 0700))
}

func TestLocalRelayTransportSendRoundTrip(t *testing.T) {
	home := installLocalRelayFixture(t)
	transport := fixtureHomeTransport(home)
	body := `it's $(id) "quoted" 'single' --force; not-shell`
	require.NoError(t, transport.Send(context.Background(), "panemux", "worker@ssh:build", "orch", body))

	rows, err := transport.Messages(context.Background(), "panemux", "", 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "panemux", rows[0].Team)
	assert.Equal(t, "worker@ssh:build", rows[0].From)
	assert.Equal(t, "orch", rows[0].To)
	assert.Equal(t, body, rows[0].Body)
	assert.NotEmpty(t, rows[0].ID)
}

func TestLocalRelayTransportDisablesSelfNamingAndPaneMarkers(t *testing.T) {
	home := t.TempDir()
	observer := `#!/bin/sh
test "${AGMSG_SELF_NAME:-}" = off
test -z "${TMUX:-}"
test -z "${TMUX_PANE:-}"
test -z "${CLAUDE_CODE_ENTRYPOINT:-}"
test -z "${CODEX_THREAD_ID:-}"
cat >/dev/null 2>/dev/null || true
`
	writeHomeScript(t, home, "api.sh", observer)
	writeHomeScript(t, home, "send.sh", observer)
	t.Setenv("AGMSG_SELF_NAME", "on")
	t.Setenv("TMUX", "/workspace/fake-socket,123,0")
	t.Setenv("TMUX_PANE", "%7")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "cli")
	t.Setenv("CODEX_THREAD_ID", "thread")
	transport := fixtureHomeTransport(home)

	require.NoError(t, transport.Send(context.Background(), "panemux", "worker", "orch", "payload"))
	_, err := transport.Messages(context.Background(), "panemux", "", 10)
	require.NoError(t, err)
}

func TestLocalRelayTransportRejectsInvalidInputBeforeExecution(t *testing.T) {
	transport := fixtureHomeTransport(t.TempDir())
	require.ErrorIs(t, transport.Send(context.Background(), "bad/team", "from", "to", "body"), relay.ErrInvalidWrite)
	require.ErrorIs(t, transport.Send(context.Background(), "team", "bad from", "to", "body"), relay.ErrInvalidWrite)
	require.ErrorIs(t, transport.Send(context.Background(), "team", "from", "bad/to", "body"), relay.ErrInvalidWrite)
	require.ErrorIs(t, transport.Send(context.Background(), "team", "from", "to", "bad\x00body"), relay.ErrInvalidWrite)
	require.ErrorIs(t, transport.Send(context.Background(), "team", "from", "to", "\n"), relay.ErrInvalidWrite)
	_, err := transport.Messages(context.Background(), "bad/team", "", 10)
	require.ErrorIs(t, err, relay.ErrInvalidWrite)
	_, err = transport.Messages(context.Background(), "team", "", 0)
	require.Error(t, err)
}

func TestLocalRelayTransportMessagesPassesBeforeIDAsData(t *testing.T) {
	home := t.TempDir()
	capture := filepath.Join(t.TempDir(), "captured-args")
	t.Setenv("CAPTURE_ARGS", capture)
	writeHomeScript(t, home, "api.sh", `#!/bin/sh
printf '%s\n' "$@" > "$CAPTURE_ARGS"
`)
	writeHomeScript(t, home, "send.sh", "#!/bin/sh\nexit 0\n")
	transport := fixtureHomeTransport(home)

	_, err := transport.Messages(context.Background(), "panemux", "opaque-before-id", 25)
	require.NoError(t, err)
	data, err := os.ReadFile(capture)
	require.NoError(t, err)
	assert.Equal(t, "get\nteams\npanemux\nmessages\n--limit\n25\n--before-id\nopaque-before-id\n", string(data))
}

func TestLocalRelayTransportMessagesParsesMessageRows(t *testing.T) {
	home := t.TempDir()
	writeHomeScript(t, home, "api.sh", `#!/bin/sh
cat <<'JSONL'
{"type":"message_sent","id":"2","team":"panemux","from":"worker@local","to":"orch","body":"payload"}
not-json

{"type":"membership","id":"ignored"}
{"type":"message_sent","id":"3","team":"panemux","from":"orch","to":"worker@local","body":"reply"}
JSONL
`)
	transport := fixtureHomeTransport(home)
	rows, err := transport.Messages(context.Background(), "panemux", "", 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "2", rows[0].ID)
	assert.Equal(t, "payload", rows[0].Body)
	assert.Equal(t, "3", rows[1].ID)
	assert.Equal(t, "reply", rows[1].Body)
}

func TestLocalRelayTransportPropagatesHomeResolutionError(t *testing.T) {
	homeErr := errors.New("home unavailable")
	transport := LocalRelayTransport{Home: func() (string, error) { return "", homeErr }}
	err := transport.Send(context.Background(), "team", "from", "to", "body")
	require.ErrorIs(t, err, relay.ErrWriteNotStored)
	require.ErrorIs(t, err, homeErr)
	_, err = transport.Messages(context.Background(), "team", "", 10)
	require.ErrorIs(t, err, homeErr)
}

func TestLocalRelayTransportMessagesReportsCommandFailure(t *testing.T) {
	home := t.TempDir()
	writeHomeScript(t, home, "api.sh", "#!/bin/sh\nprintf '%s\n' 'api failed' >&2\nexit 7\n")
	transport := fixtureHomeTransport(home)
	_, err := transport.Messages(context.Background(), "panemux", "", 10)
	require.ErrorContains(t, err, "api.sh")
	require.ErrorContains(t, err, "api failed")
}

func TestLocalRelayTransportRequiresAbsoluteHome(t *testing.T) {
	transport := LocalRelayTransport{Home: func() (string, error) { return "relative-home", nil }}
	err := transport.Send(context.Background(), "team", "from", "to", "body")
	require.ErrorContains(t, err, "absolute")
	_, err = transport.Messages(context.Background(), "team", "", 10)
	require.ErrorContains(t, err, "absolute")
}

func TestLocalRelayTransportTrimsTrailingNewlinesLikeAgmsg(t *testing.T) {
	home := installLocalRelayFixture(t)
	transport := fixtureHomeTransport(home)
	require.NoError(t, transport.Send(context.Background(), "panemux", "worker", "orch", "payload\n\n"))
	rows, err := transport.Messages(context.Background(), "panemux", "", 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "payload", rows[0].Body)
	assert.False(t, strings.HasSuffix(rows[0].Body, "\n"))
}

func TestLocalRelayTransportSendPassesArgumentsAsData(t *testing.T) {
	home := t.TempDir()
	capture := filepath.Join(t.TempDir(), "captured-send-args")
	t.Setenv("CAPTURE_ARGS", capture)
	writeHomeScript(t, home, "send.sh", `#!/bin/sh
printf '%s\n' "$@" > "$CAPTURE_ARGS"
cat > /dev/null
`)
	transport := fixtureHomeTransport(home)
	require.NoError(t, transport.Send(context.Background(), "panemux", "worker@ssh:build", "orch", "body"))
	data, err := os.ReadFile(capture)
	require.NoError(t, err)
	assert.Equal(t, "panemux\nworker@ssh:build\norch\n--body\n-\n--force\n", string(data),
		"the body never becomes an argument; option-like bodies stay on stdin")
}

func TestLocalRelayTransportRejectsNonpositiveLimitBeforeExecution(t *testing.T) {
	home := t.TempDir()
	marker := filepath.Join(t.TempDir(), "executed")
	writeHomeScript(t, home, "api.sh", "#!/bin/sh\ntouch \""+marker+"\"\nexit 0\n")
	transport := fixtureHomeTransport(home)
	for _, limit := range []int{0, -1} {
		_, err := transport.Messages(context.Background(), "team", "", limit)
		require.ErrorContains(t, err, "limit must be positive")
	}
	_, err := os.Stat(marker)
	require.ErrorIs(t, err, os.ErrNotExist, "validation must happen before api.sh can run")
}

func TestLocalRelayTransportClassifiesNormalSendFailureAsNotStored(t *testing.T) {
	home := t.TempDir()
	writeHomeScript(t, home, "send.sh", "#!/bin/sh\n"+
		"printf '%s\n' 'send.sh: the message was not stored; nothing was sent' >&2\nexit 1\n")
	transport := fixtureHomeTransport(home)
	err := transport.Send(context.Background(), "panemux", "worker@ssh:build", "orch", "payload")
	require.ErrorIs(t, err, relay.ErrWriteNotStored)
}

func TestLocalRelayTransportLeavesSignalledSendUncertain(t *testing.T) {
	home := t.TempDir()
	writeHomeScript(t, home, "send.sh", "#!/bin/sh\nkill -TERM $$\n")
	transport := fixtureHomeTransport(home)
	err := transport.Send(context.Background(), "panemux", "worker@ssh:build", "orch", "payload")
	require.Error(t, err)
	require.NotErrorIs(t, err, relay.ErrWriteNotStored)
}

func TestLocalRelayTransportClassifiesPreExecutionFailureAsNotStored(t *testing.T) {
	transport := LocalRelayTransport{Home: func() (string, error) { return "relative-home", nil }}
	err := transport.Send(context.Background(), "team", "from", "to", "body")
	require.ErrorIs(t, err, relay.ErrWriteNotStored)
}

func TestLocalRelayTransportMembersParsesJSONL(t *testing.T) {
	members := parseLocalRelayMembers([]byte(`{"name":"alice","types":["codex"]}
not-json
{"name":"bob"}
{"types":["missing-name"]}
`))
	assert.Equal(t, []string{"alice", "bob"}, members)
}

func TestLocalRelayTransportMessagesParsesTimestamp(t *testing.T) {
	rows := parseLocalRelayHistoryRows([]byte(
		`{"type":"message_sent","id":"1","team":"panemux",` +
			`"from":"a","to":"b","body":"body","at":"2026-12-31T12:34:56Z"}` + "\n",
	))
	require.Len(t, rows, 1)
	assert.Equal(t, 2026, rows[0].At.Year())
	assert.Equal(t, 12, int(rows[0].At.Month()))
	assert.Equal(t, 34, rows[0].At.Minute())
}

func TestLocalRelayTransportMembersExecutesAndPropagatesFailures(t *testing.T) {
	t.Run("validation", func(t *testing.T) {
		transport := fixtureHomeTransport(t.TempDir())
		_, err := transport.Members(context.Background(), "bad/team")
		require.ErrorIs(t, err, relay.ErrInvalidWrite)
	})
	t.Run("success", func(t *testing.T) {
		home := t.TempDir()
		writeHomeScript(t, home, "api.sh", `#!/bin/sh
cat <<'JSONL'
{"name":"alice"}
{"name":"bob"}
JSONL
`)
		transport := fixtureHomeTransport(home)
		members, err := transport.Members(context.Background(), "panemux")
		require.NoError(t, err)
		assert.Equal(t, []string{"alice", "bob"}, members)
	})
	t.Run("command failure", func(t *testing.T) {
		home := t.TempDir()
		writeHomeScript(t, home, "api.sh", "#!/bin/sh\nprintf '%s\n' 'members failed' >&2\nexit 7\n")
		transport := fixtureHomeTransport(home)
		_, err := transport.Members(context.Background(), "panemux")
		require.ErrorContains(t, err, "api.sh members")
		require.ErrorContains(t, err, "members failed")
	})
}

func TestLocalRelayTransportMembersParserSkipsBlankLines(t *testing.T) {
	members := parseLocalRelayMembers([]byte("\n{\"name\":\"alice\"}\n  \n{\"name\":\"bob\"}\n"))
	assert.Equal(t, []string{"alice", "bob"}, members)
}
