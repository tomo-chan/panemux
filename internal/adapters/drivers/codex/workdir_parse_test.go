package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustJSONLine(t *testing.T, value any) string {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	return string(data) + "\n"
}

func codexExecCommandRecord(t *testing.T, cmd, workdir string) string {
	t.Helper()

	type commandArguments struct {
		Cmd     string `json:"cmd"`
		Workdir string `json:"workdir"`
	}
	type responseItemPayload struct {
		Type      string `json:"type"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	argsJSON, err := json.Marshal(commandArguments{Cmd: cmd, Workdir: workdir})
	require.NoError(t, err)

	return mustJSONLine(t, codexSessionRecord{
		Type: "response_item",
		Payload: mustRawJSON(t, responseItemPayload{
			Type:      "function_call",
			Name:      "exec_command",
			Arguments: string(argsJSON),
		}),
	})
}

func mustRawJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	return data
}

func readCodexSessionCWD(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return parseCodexSessionCWD(data)
}

func TestCodexSessionPath(t *testing.T) {
	path, ok := codexSessionPath([]string{
		"/tmp/other.log",
		"/Users/demo/.codex/sessions/2026/05/17/rollout.jsonl",
	})
	require.True(t, ok)
	assert.Equal(t, "/Users/demo/.codex/sessions/2026/05/17/rollout.jsonl", path)
}

func TestReadCodexSessionCWD_PrefersTurnContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	content := "" +
		"{\"type\":\"session_meta\",\"payload\":{\"cwd\":\"/repo/main\"}}\n" +
		"{\"type\":\"turn_context\",\"payload\":{\"cwd\":\"/tmp/worktree-a\"}}\n" +
		"{\"type\":\"turn_context\",\"payload\":{\"cwd\":\"/tmp/worktree-b\"}}\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))

	cwd, err := readCodexSessionCWD(path)
	require.NoError(t, err)
	assert.Equal(t, "/tmp/worktree-b", cwd)
}

func TestReadCodexSessionCWD_FallsBackToSessionMeta(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	content := "{\"type\":\"session_meta\",\"payload\":{\"cwd\":\"/repo/main\"}}\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))

	cwd, err := readCodexSessionCWD(path)
	require.NoError(t, err)
	assert.Equal(t, "/repo/main", cwd)
}

func TestReadCodexSessionCWD_PrefersLatestExecCommandWorkdir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	content := "" +
		"{\"type\":\"session_meta\",\"payload\":{\"cwd\":\"/repo/main\"}}\n" +
		"{\"type\":\"turn_context\",\"payload\":{\"cwd\":\"/repo/main\"}}\n" +
		codexExecCommandRecord(t, "git status --short --branch", "/tmp/worktree-a") +
		codexExecCommandRecord(t, "go test ./...", "/tmp/worktree-b")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))

	cwd, err := readCodexSessionCWD(path)
	require.NoError(t, err)
	assert.Equal(t, "/tmp/worktree-b", cwd)
}

func TestReadCodexSessionCWD_PrefersExecCommandWorkdirEvenWhenTurnContextAppearsLater(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	content := "" +
		"{\"type\":\"session_meta\",\"payload\":{\"cwd\":\"/repo/main\"}}\n" +
		codexExecCommandRecord(t, "git status", "/tmp/worktree-from-command") +
		"{\"type\":\"turn_context\",\"payload\":{\"cwd\":\"/repo/main\"}}\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))

	cwd, err := readCodexSessionCWD(path)
	require.NoError(t, err)
	assert.Equal(t, "/tmp/worktree-from-command", cwd)
}

func TestParseCodexSessionCWD_LargeExecCommandRecord(t *testing.T) {
	data := []byte(
		codexExecCommandRecord(
			t,
			"printf '%s' '"+strings.Repeat("x", 70_000)+"'",
			"/tmp/worktree-from-large-command",
		),
	)

	cwd, err := parseCodexSessionCWD(data)
	require.NoError(t, err)
	assert.Equal(t, "/tmp/worktree-from-large-command", cwd)
}

func TestParseCodexSessionCWD_IgnoresMalformedAndUnknownRecords(t *testing.T) {
	data := []byte("" +
		"not-json\n" +
		"{\"type\":\"unknown\",\"payload\":{\"cwd\":\"/ignored\"}}\n" +
		"{\"type\":\"turn_context\",\"payload\":\"not-an-object\"}\n" +
		"{\"type\":\"response_item\",\"payload\":\"not-an-object\"}\n" +
		"{\"type\":\"response_item\",\"payload\":{\"type\":\"function_call_output\"," +
		"\"name\":\"exec_command\",\"arguments\":\"{\\\"workdir\\\":\\\"/ignored\\\"}\"}}\n" +
		"{\"type\":\"response_item\",\"payload\":{\"type\":\"function_call\"," +
		"\"name\":\"other\",\"arguments\":\"{\\\"workdir\\\":\\\"/ignored\\\"}\"}}\n" +
		"{\"type\":\"response_item\",\"payload\":{\"type\":\"function_call\"," +
		"\"name\":\"exec_command\",\"arguments\":\"\"}}\n" +
		"{\"type\":\"response_item\",\"payload\":{\"type\":\"function_call\"," +
		"\"name\":\"exec_command\",\"arguments\":\"{\"}}\n" +
		"{\"type\":\"session_meta\",\"payload\":{\"cwd\":\"/repo/main\"}}\n")

	cwd, err := parseCodexSessionCWD(data)
	require.NoError(t, err)
	assert.Equal(t, "/repo/main", cwd)
}

func TestCodexSessionPathFindsNothingWithoutACodexRollout(t *testing.T) {
	path, ok := codexSessionPath([]string{"/tmp/other.log", "/home/user/.codex/not-sessions/rollout.txt"})

	assert.False(t, ok)
	assert.Empty(t, path)
}

func TestParseCodexSessionCWD_EmptyAndUnterminatedLines(t *testing.T) {
	data := []byte("\n{\"type\":\"turn_context\",\"payload\":{\"cwd\":\"/tmp/worktree\"}}")

	cwd, err := parseCodexSessionCWD(data)
	require.NoError(t, err)
	assert.Equal(t, "/tmp/worktree", cwd)
}
