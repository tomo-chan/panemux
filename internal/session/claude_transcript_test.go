package session

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/homedir"
	"panemux/internal/ports"
)

// forgetHomeSubdirFileMismatches clears the once-per-file log guard so a test
// starts from a state where nothing has been reported yet.
func forgetHomeSubdirFileMismatches(t *testing.T) {
	t.Helper()
	reset := func() {
		homeSubdirFileMismatches.mu.Lock()
		defer homeSubdirFileMismatches.mu.Unlock()
		homeSubdirFileMismatches.seen = nil
	}
	reset()
	t.Cleanup(reset)
}

func writeTranscript(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0750))
	require.NoError(t, os.WriteFile(path, []byte(`{"cwd":"/workspace/user/project"}`+"\n"), 0600))
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(orig) })
	return &buf
}

func homeSubdirLookup(preferredDir, filename string) ports.HomeSubdirFileLookup {
	return ports.HomeSubdirFileLookup{
		Root: ".claude/projects", PreferredDir: preferredDir, Filename: filename,
		Key: filename[:len(filename)-len(".jsonl")], Label: "claude transcript",
	}
}

func resolveHomeSubdirFile(t *testing.T, preferredDir, filename string) string {
	t.Helper()
	for dir := range (localWorkdirHost{}).HomeSubdirFileDirs(homeSubdirLookup(preferredDir, filename)) {
		localDir, err := localWorkdirPath(dir)
		require.NoError(t, err)
		return filepath.Join(localDir, filename)
	}
	t.Fatal("the host always yields the preferred directory")
	return ""
}

func useProjectsHome(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	homedir.SetForTest(t, home)
	return home, filepath.Join(home, ".claude", "projects")
}

func TestResolveHomeSubdirFile_UsesTheDerivedPathWhenItIsThere(t *testing.T) {
	forgetHomeSubdirFileMismatches(t)
	_, projects := useProjectsHome(t)
	derived := filepath.Join(projects, "-workspace-user-project", "session-1.jsonl")
	writeTranscript(t, derived)
	logged := captureLog(t)

	got := resolveHomeSubdirFile(t, "-workspace-user-project", "session-1.jsonl")

	assert.Equal(t, derived, got)
	assert.Empty(t, logged.String(), "the fast path is the normal case and must stay quiet")
}

// The directory encoding is observed vendor behavior, so a future release
// changing it must not silently cost the pane its worktree. The host-side
// fallback is generic: it scans one level for the fixed filename.
func TestResolveHomeSubdirFile_FallsBackWhenTheDirWasEncodedDifferently(t *testing.T) {
	forgetHomeSubdirFileMismatches(t)
	_, projects := useProjectsHome(t)
	// An encoding panemux does not derive: dots kept as dots.
	actual := filepath.Join(projects, "-workspace-user-my.project", "session-1.jsonl")
	writeTranscript(t, actual)
	logged := captureLog(t)

	got := resolveHomeSubdirFile(t, "-workspace-user-my-project", "session-1.jsonl")

	assert.Equal(t, actual, got)
	assert.Contains(t, logged.String(), "session-1")
	assert.Contains(t, logged.String(), "-workspace-user-my-project", "the log must name what was derived")
	assert.Contains(t, logged.String(), "-workspace-user-my.project", "and what was found instead")
}

func TestResolveHomeSubdirFile_LogsOneMismatchPerFileRatherThanPerLookup(t *testing.T) {
	forgetHomeSubdirFileMismatches(t)
	_, projects := useProjectsHome(t)
	writeTranscript(t, filepath.Join(projects, "-workspace-user-my.project", "session-1.jsonl"))
	logged := captureLog(t)

	for range 5 {
		resolveHomeSubdirFile(t, "-workspace-user-my-project", "session-1.jsonl")
	}

	assert.Equal(t, 1, bytes.Count(logged.Bytes(), []byte("claude transcript")))
}

func TestResolveHomeSubdirFile_NoFileAnywhere_ReturnsTheDerivedPath(t *testing.T) {
	forgetHomeSubdirFileMismatches(t)
	_, projects := useProjectsHome(t)
	require.NoError(t, os.MkdirAll(filepath.Join(projects, "-other-project"), 0750))
	logged := captureLog(t)

	got := resolveHomeSubdirFile(t, "-workspace-user-project", "session-1.jsonl")

	assert.Equal(t, filepath.Join(projects, "-workspace-user-project", "session-1.jsonl"), got)
	assert.Empty(t, logged.String(), "a session with no file at all is not a mismatch worth reporting")
}

func TestResolveHomeSubdirFile_MissingRootDirectory_ReturnsTheDerivedPath(t *testing.T) {
	forgetHomeSubdirFileMismatches(t)
	home := t.TempDir()
	homedir.SetForTest(t, home)

	got := resolveHomeSubdirFile(t, "-workspace-user-project", "session-1.jsonl")

	assert.Equal(t, filepath.Join(home, ".claude", "projects", "-workspace-user-project", "session-1.jsonl"), got)
}

// This pins what "bounded" means: one level down, one candidate per project
// directory, and only the fixed filename.
func TestResolveHomeSubdirFile_ScanIgnoresNonDirectoriesAndOtherFiles(t *testing.T) {
	forgetHomeSubdirFileMismatches(t)
	_, projects := useProjectsHome(t)
	require.NoError(t, os.MkdirAll(projects, 0750))
	require.NoError(t, os.WriteFile(filepath.Join(projects, "session-1.jsonl"), []byte("{}"), 0600))
	writeTranscript(t, filepath.Join(projects, "-a-project", "session-2.jsonl"))
	writeTranscript(t, filepath.Join(projects, "-b-project", "nested", "session-1.jsonl"))
	wanted := filepath.Join(projects, "-c-project", "session-1.jsonl")
	writeTranscript(t, wanted)

	got := resolveHomeSubdirFile(t, "-workspace-user-project", "session-1.jsonl")

	assert.Equal(t, wanted, got)
}

// TestClaudeSessionCWDs_ReadsATranscriptFromAnUnexpectedProjectDir is the
// acceptance check end to end: the pane still learns its worktree when the
// derived directory name is wrong.
func TestClaudeSessionCWDs_ReadsATranscriptFromAnUnexpectedProjectDir(t *testing.T) {
	forgetHomeSubdirFileMismatches(t)
	home := t.TempDir()
	homedir.SetForTest(t, home)

	sessionMeta := filepath.Join(home, ".claude", "sessions", "220.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(sessionMeta), 0750))
	require.NoError(t, os.WriteFile(sessionMeta, []byte(
		`{"pid":220,"sessionId":"session-123","cwd":"/workspace/user/my.project"}`,
	), 0600))

	// Stored under an encoding panemux does not derive.
	transcript := filepath.Join(
		home, ".claude", "projects", "-workspace-user-my.project", "session-123.jsonl",
	)
	require.NoError(t, os.MkdirAll(filepath.Dir(transcript), 0750))
	require.NoError(t, os.WriteFile(transcript, []byte(
		`{"type":"assistant","cwd":"/workspace/user/my.project/worktree",`+
			`"message":{"content":[{"type":"text","text":"ok"}]}}`+"\n",
	), 0600))

	cwds, err := testPaneAgentResolver().ResolveActiveWorkdirs(ports.ActiveWorkdirObservation{
		RootPID:   220,
		BaseCWD:   "/workspace/user/my.project",
		Host:      localWorkdirHost{},
		Processes: []ports.PaneProcess{{PID: 220, PPID: 1, Command: "claude"}},
		CWDOf: func(int) (string, error) {
			return "", nil
		},
	})

	require.NoError(t, err)
	assert.Equal(t, []string{"/workspace/user/my.project/worktree"}, cwds)
}
