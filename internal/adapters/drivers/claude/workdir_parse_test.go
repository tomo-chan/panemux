package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseClaudeProjectCWD_PrefersLatestTrackedFileBackup(t *testing.T) {
	worktreeDir := filepath.Join(t.TempDir(), "panemux-worktree")
	require.NoError(t, os.MkdirAll(worktreeDir, 0755))
	targetFile := filepath.Join(worktreeDir, "AGENTS.md")
	require.NoError(t, os.WriteFile(targetFile, []byte("test"), 0600))

	prefix := "{\"type\":\"file-history-snapshot\",\"snapshot\":{\"trackedFileBackups\":"
	data := []byte(
		prefix +
			"{\"/Users/demo/.claude/plans/demo.md\":{},\"" +
			targetFile +
			"\":{}}}}\n",
	)

	cwd, err := parseClaudeProjectCWD(data)
	require.NoError(t, err)
	assert.Equal(t, worktreeDir, cwd)
}

func TestParseClaudeProjectCWD_PrefersLatestTopLevelCWD(t *testing.T) {
	data := []byte("" +
		"{\"type\":\"user\",\"cwd\":\"/repo/main\"}\n" +
		"{\"type\":\"assistant\",\"cwd\":\"/tmp/worktree-a\"," +
		"\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"hi\"}]}}\n" +
		"{\"type\":\"attachment\",\"cwd\":\"/tmp/worktree-b\"}\n" +
		"{\"type\":\"system\",\"subtype\":\"turn_duration\",\"cwd\":\"/tmp/worktree-c\"}\n")

	cwd, err := parseClaudeProjectCWD(data)
	require.NoError(t, err)
	assert.Equal(t, "/tmp/worktree-c", cwd)
}

func TestParseClaudeProjectCWD_PrefersTopLevelCWDOverToolPaths(t *testing.T) {
	worktreeDir := filepath.Join(t.TempDir(), "panemux-worktree")
	require.NoError(t, os.MkdirAll(worktreeDir, 0755))
	targetFile := filepath.Join(worktreeDir, "AGENTS.md")
	require.NoError(t, os.WriteFile(targetFile, []byte("test"), 0600))

	data := []byte("" +
		"{\"type\":\"assistant\",\"cwd\":\"/repo/main\",\"message\":{\"content\":[" +
		"{\"type\":\"tool_use\",\"name\":\"Read\",\"input\":{\"file_path\":\"" + targetFile + "\"}}" +
		"]}}\n")

	cwd, err := parseClaudeProjectCWD(data)
	require.NoError(t, err)
	assert.Equal(t, "/repo/main", cwd)
}

func TestParseClaudeProjectCWD_FallsBackWhenTopLevelCWDMissing(t *testing.T) {
	worktreeDir := filepath.Join(t.TempDir(), "panemux-worktree")
	require.NoError(t, os.MkdirAll(worktreeDir, 0755))

	data := []byte(
		"{\"type\":\"assistant\",\"message\":{\"content\":[" +
			"{\"type\":\"tool_use\",\"name\":\"Bash\",\"input\":{\"command\":\"cd " +
			worktreeDir +
			" && git status\"}}]}}\n",
	)

	cwd, err := parseClaudeProjectCWD(data)
	require.NoError(t, err)
	assert.Equal(t, worktreeDir, cwd)
}

func TestParseClaudeProjectCWD_PrefersBashCDWorktree(t *testing.T) {
	worktreeDir := filepath.Join(t.TempDir(), "panemux-worktree")
	require.NoError(t, os.MkdirAll(worktreeDir, 0755))

	prefix := "{\"type\":\"assistant\",\"message\":{\"content\":["
	data := []byte(
		prefix +
			"{\"type\":\"tool_use\",\"name\":\"Bash\",\"input\":{\"command\":\"cd " +
			worktreeDir +
			" && git status\"}}]}}\n",
	)

	cwd, err := parseClaudeProjectCWD(data)
	require.NoError(t, err)
	assert.Equal(t, worktreeDir, cwd)
}

// TestParseClaudeProjectCWD_PrefersBashCDWorktreeOverTopLevelCWD encodes a
// bug reproduced against a real Claude Code transcript: the top-level `cwd`
// field on every record always reflects the CLI's own launch directory, not
// wherever a `Bash` tool call's `cd X && ...` actually executed, because the
// interactive Claude process's own OS-level cwd never changes for its
// lifetime — only the individual tool call records the real execution
// directory. If `cwd` is naively preferred whenever present (as it always
// is in real transcripts), the resolver can never detect a sibling-worktree
// divergence reached via a plain Bash `cd`, mirroring the same class of
// problem already solved for Codex (see claudeBashCDPattern and
// docs/architecture.md's Codex `workdir` precedence).
func TestParseClaudeProjectCWD_PrefersBashCDWorktreeOverTopLevelCWD(t *testing.T) {
	worktreeDir := filepath.Join(t.TempDir(), "panemux-worktree")
	require.NoError(t, os.MkdirAll(worktreeDir, 0755))

	data := []byte(
		"{\"type\":\"assistant\",\"cwd\":\"/repo/main\",\"message\":{\"content\":[" +
			"{\"type\":\"tool_use\",\"name\":\"Bash\",\"input\":{\"command\":\"cd " +
			worktreeDir +
			" && git status\"}}]}}\n" +
			"{\"type\":\"assistant\",\"cwd\":\"/repo/main\",\"message\":{\"content\":[" +
			"{\"type\":\"text\",\"text\":\"done\"}]}}\n",
	)

	cwd, err := parseClaudeProjectCWD(data)
	require.NoError(t, err)
	assert.Equal(t, worktreeDir, cwd)
}

// TestParseClaudeProjectCWD_BashCDPersistsOverLaterWeakerSignals documents
// an intentional asymmetry: a Bash `cd` target is a durable "the agent has
// moved its base of operations here" signal, so once seen it stays
// authoritative for the rest of the transcript — later top-level `cwd`
// records and later file-touch paths cannot displace it, since neither is
// reliable enough evidence that the agent moved back. Only a later Bash
// `cd` target can replace it. See docs/architecture.md's "Pane Git/PR
// resolution" section.
func TestParseClaudeProjectCWD_BashCDPersistsOverLaterWeakerSignals(t *testing.T) {
	worktreeDir := filepath.Join(t.TempDir(), "panemux-worktree")
	require.NoError(t, os.MkdirAll(worktreeDir, 0755))
	unrelatedFile := filepath.Join(t.TempDir(), "unrelated", "notes.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(unrelatedFile), 0755))

	data := []byte(
		"{\"type\":\"assistant\",\"cwd\":\"/repo/main\",\"message\":{\"content\":[" +
			"{\"type\":\"tool_use\",\"name\":\"Bash\",\"input\":{\"command\":\"cd " +
			worktreeDir +
			" && git status\"}}]}}\n" +
			// A later record's top-level cwd is still pinned to the launch
			// directory, and a later file-touch reads some unrelated file —
			// neither should displace the earlier Bash cd target.
			"{\"type\":\"assistant\",\"cwd\":\"/repo/main\",\"message\":{\"content\":[" +
			"{\"type\":\"tool_use\",\"name\":\"Read\",\"input\":{\"file_path\":\"" +
			unrelatedFile +
			"\"}}]}}\n",
	)

	cwd, err := parseClaudeProjectCWD(data)
	require.NoError(t, err)
	assert.Equal(t, worktreeDir, cwd)
}

func TestParseClaudeProjectCWD_LargeTopLevelCWDRecord(t *testing.T) {
	data := []byte(
		"{\"type\":\"assistant\",\"cwd\":\"/tmp/worktree-from-large-record\",\"message\":{\"content\":[" +
			"{\"type\":\"text\",\"text\":\"" + strings.Repeat("x", 70_000) + "\"}" +
			"]}}\n",
	)

	cwd, err := parseClaudeProjectCWD(data)
	require.NoError(t, err)
	assert.Equal(t, "/tmp/worktree-from-large-record", cwd)
}

func TestParseClaudeProjectCWD_LargeTopLevelCWDRecord_WithoutTrailingNewline(t *testing.T) {
	data := []byte(
		"{\"type\":\"assistant\",\"cwd\":\"/tmp/worktree-without-trailing-newline\",\"message\":{\"content\":[" +
			"{\"type\":\"text\",\"text\":\"" + strings.Repeat("x", 70_000) + "\"}" +
			"]}}",
	)

	cwd, err := parseClaudeProjectCWD(data)
	require.NoError(t, err)
	assert.Equal(t, "/tmp/worktree-without-trailing-newline", cwd)
}

func TestLatestClaudeTrackedPath_IsDeterministic(t *testing.T) {
	backups := map[string]json.RawMessage{
		"/tmp/repo-main/AGENTS.md":       {},
		"/tmp/repo-worktree/README.md":   {},
		"/Users/demo/.claude/plans/x.md": {},
	}

	first := latestClaudeTrackedPath(backups)
	for range 20 {
		assert.Equal(t, first, latestClaudeTrackedPath(backups))
	}
	assert.Equal(t, "/tmp/repo-worktree/README.md", first)
}

func TestParseClaudeProjectCWD_TrackedBackupTieBreakUsesAlphabeticalLastPath(t *testing.T) {
	dir := t.TempDir()
	mainFile := filepath.Join(dir, "repo-main", "AGENTS.md")
	worktreeFile := filepath.Join(dir, "repo-worktree", "README.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(mainFile), 0755))
	require.NoError(t, os.MkdirAll(filepath.Dir(worktreeFile), 0755))
	require.NoError(t, os.WriteFile(mainFile, []byte("main"), 0600))
	require.NoError(t, os.WriteFile(worktreeFile, []byte("worktree"), 0600))

	data := []byte(
		"{\"type\":\"file-history-snapshot\",\"snapshot\":{\"trackedFileBackups\":{" +
			"\"" + mainFile + "\":{}," +
			"\"" + worktreeFile + "\":{}" +
			"}}}\n",
	)

	cwd, err := parseClaudeProjectCWD(data)
	require.NoError(t, err)
	assert.Equal(t, filepath.Dir(worktreeFile), cwd)
}

func TestParseClaudeProjectCWD_NoSignalsReturnsEmpty(t *testing.T) {
	cwd, err := parseClaudeProjectCWD([]byte("\n{\"type\":\"user\",\"cwd\":\"\"}\n"))

	require.NoError(t, err)
	assert.Empty(t, cwd)
}

func TestClaudeRecordPathIgnoresMalformedJSON(t *testing.T) {
	cwd, candidate := claudeRecordPath([]byte("not-json"))

	assert.Empty(t, cwd)
	assert.Empty(t, candidate.Path)
	assert.False(t, candidate.IsDir)
}

func TestLatestClaudeTrackedPathEmptyWhenEveryPathIsAuxiliary(t *testing.T) {
	path := latestClaudeTrackedPath(map[string]json.RawMessage{
		"/Users/demo/.claude/plans/demo.md": {},
	})

	assert.Empty(t, path)
	assert.Empty(t, latestClaudeTrackedPath(nil))
}

func TestParseClaudeProjectCWD_IgnoresUnusableToolUses(t *testing.T) {
	data := []byte("" +
		"{\"type\":\"assistant\",\"message\":{\"content\":[" +
		"{\"type\":\"tool_use\",\"name\":\"Read\",\"input\":\"not-an-object\"}," +
		"{\"type\":\"tool_use\",\"name\":\"Read\",\"input\":{}}," +
		"{\"type\":\"tool_use\",\"name\":\"Read\",\"input\":{\"file_path\":\"/Users/demo/.claude/plans/demo.md\"}}," +
		"{\"type\":\"tool_use\",\"name\":\"Bash\",\"input\":\"not-an-object\"}," +
		"{\"type\":\"tool_use\",\"name\":\"Bash\",\"input\":{\"command\":\"echo no-cd\"}}," +
		"{\"type\":\"tool_use\",\"name\":\"UnknownTool\",\"input\":{\"file_path\":\"/ignored/file\"}}" +
		"]}}\n")

	cwd, err := parseClaudeProjectCWD(data)
	require.NoError(t, err)
	assert.Empty(t, cwd)
}

func TestClaudeToolPathIgnoresMalformedToolUseJSON(t *testing.T) {
	candidate := claudeToolPath(json.RawMessage("not-json"))

	assert.Empty(t, candidate.Path)
	assert.False(t, candidate.IsDir)
}

func TestClaudeBashCommandDirFindsNothingWithoutACDCommand(t *testing.T) {
	assert.Empty(t, claudeBashCommandDir("echo no-cd"))
}
