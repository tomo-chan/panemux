package session

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/homedir"
)

type devinSessionQueryCall struct {
	dbPath string
	query  string
}

func stubDevinProcesses(t *testing.T, processes []processInfo, err error) {
	t.Helper()
	original := listProcessesFn
	t.Cleanup(func() { listProcessesFn = original })
	listProcessesFn = func() ([]processInfo, error) { return processes, err }
}

func stubDevinSessionQuery(t *testing.T, cwd string, queryErr error) *[]devinSessionQueryCall {
	t.Helper()
	original := queryDevinSessionCWDFn
	calls := &[]devinSessionQueryCall{}
	t.Cleanup(func() { queryDevinSessionCWDFn = original })
	queryDevinSessionCWDFn = func(dbPath, query string) (string, error) {
		*calls = append(*calls, devinSessionQueryCall{dbPath: dbPath, query: query})
		return cwd, queryErr
	}
	return calls
}

func writeDevinLock(t *testing.T, home, sessionID, content string) {
	t.Helper()
	dir := filepath.Join(home, ".local", "share", "devin", "cli", "session_locks")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, sessionID+".lock"), []byte(content), 0600))
}

func writeDevinSessionsDBPlaceholder(t *testing.T, home string) string {
	t.Helper()
	dir := filepath.Join(home, ".local", "share", "devin", "cli")
	require.NoError(t, os.MkdirAll(dir, 0700))
	dbPath := filepath.Join(dir, "sessions.db")
	require.NoError(t, os.WriteFile(dbPath, []byte("placeholder"), 0600))
	return dbPath
}

func createDevinSessionsDB(t *testing.T, dbPath string) {
	t.Helper()
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 is not on PATH")
	}
	out, err := exec.Command(sqlite, dbPath, //nolint:gosec // this test's own database
		"CREATE TABLE sessions (id TEXT PRIMARY KEY, working_directory TEXT NOT NULL, hidden INTEGER NOT NULL DEFAULT 0);"+
			"INSERT INTO sessions VALUES ('persistent-boursin', '/workspace/user/project', 0);"+
			"INSERT INTO sessions VALUES ('hidden-session', '/workspace/user/hidden', 1);"+
			"INSERT INTO sessions VALUES ('spacey-session', '/workspace/user/project ', 0);",
	).CombinedOutput()
	require.NoError(t, err, string(out))
}

func devinProcessTree() []processInfo {
	return []processInfo{
		{PID: 110, PPID: 100, Command: "/bin/zsh"},
		{PID: 220, PPID: 110, Command: "devin"},
		{PID: 230, PPID: 220, Command: "devin acp"},
	}
}

func TestLocalDevinSessionForPID_FindsDirectPIDLock(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	stubDevinProcesses(t, devinProcessTree(), nil)
	writeDevinLock(t, home, "persistent-boursin", "220\n")
	dbPath := writeDevinSessionsDBPlaceholder(t, home)
	queries := stubDevinSessionQuery(t, "/workspace/user/project", nil)

	sessionID, cwd, err := localWorkdirHost{}.devinSessionForPID(220)

	require.NoError(t, err)
	assert.Equal(t, "persistent-boursin", sessionID)
	assert.Equal(t, "/workspace/user/project", cwd)
	require.Len(t, *queries, 1)
	assert.Equal(t, dbPath, (*queries)[0].dbPath)
	assert.Equal(t,
		"SELECT working_directory FROM sessions WHERE id = 'persistent-boursin' AND hidden = 0 LIMIT 1",
		(*queries)[0].query,
	)
}

func TestLocalDevinSessionForPID_FindsDescendantAcpPIDLock(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	stubDevinProcesses(t, devinProcessTree(), nil)
	writeDevinLock(t, home, "persistent-boursin", "230\n")
	writeDevinSessionsDBPlaceholder(t, home)
	queries := stubDevinSessionQuery(t, "/workspace/user/project", nil)

	sessionID, cwd, err := localWorkdirHost{}.devinSessionForPID(220)

	require.NoError(t, err)
	assert.Equal(t, "persistent-boursin", sessionID)
	assert.Equal(t, "/workspace/user/project", cwd)
	assert.Len(t, *queries, 1)
}

func TestLocalDevinSessionForPID_MissingLockDirectoryFindsNoSession(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	stubDevinProcesses(t, devinProcessTree(), nil)

	sessionID, cwd, err := localWorkdirHost{}.devinSessionForPID(220)

	require.NoError(t, err)
	assert.Empty(t, sessionID)
	assert.Empty(t, cwd)
}

func TestLocalDevinSessionForPID_IgnoresInvalidSessionIDFilenames(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	stubDevinProcesses(t, devinProcessTree(), nil)
	for _, sessionID := range []string{
		"-leading-hyphen", "_leading-underscore", ".hidden", "bad;id", "bad.id", strings.Repeat("a", 129),
	} {
		writeDevinLock(t, home, sessionID, "220\n")
	}

	sessionID, cwd, err := localWorkdirHost{}.devinSessionForPID(220)

	require.NoError(t, err)
	assert.Empty(t, sessionID)
	assert.Empty(t, cwd)
}

func TestLocalDevinSessionForPID_IgnoresMalformedAndUnrelatedLockPIDs(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	stubDevinProcesses(t, devinProcessTree(), nil)
	writeDevinLock(t, home, "malformed-session", "not-a-pid\n")
	writeDevinLock(t, home, "other-session", "999\n")

	sessionID, cwd, err := localWorkdirHost{}.devinSessionForPID(220)

	require.NoError(t, err)
	assert.Empty(t, sessionID)
	assert.Empty(t, cwd)
}

func TestLocalDevinSessionForPID_MissingDatabaseKeepsTheSessionID(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	stubDevinProcesses(t, devinProcessTree(), nil)
	writeDevinLock(t, home, "persistent-boursin", "220\n")
	queries := stubDevinSessionQuery(t, "/workspace/user/project", nil)

	sessionID, cwd, err := localWorkdirHost{}.devinSessionForPID(220)

	require.NoError(t, err)
	assert.Equal(t, "persistent-boursin", sessionID)
	assert.Empty(t, cwd)
	assert.Empty(t, *queries, "a missing sessions.db is not queried")
}

func TestLocalDevinSessionForPID_MissingSQLiteKeepsTheSessionID(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	stubDevinProcesses(t, devinProcessTree(), nil)
	writeDevinLock(t, home, "persistent-boursin", "220\n")
	writeDevinSessionsDBPlaceholder(t, home)
	stubDevinSessionQuery(t, "", fmt.Errorf("run sqlite3: %w", exec.ErrNotFound))

	sessionID, cwd, err := localWorkdirHost{}.devinSessionForPID(220)

	require.NoError(t, err)
	assert.Equal(t, "persistent-boursin", sessionID)
	assert.Empty(t, cwd)
}

func TestLocalDevinSessionForPID_PropagatesAQueryFailure(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	stubDevinProcesses(t, devinProcessTree(), nil)
	writeDevinLock(t, home, "persistent-boursin", "220\n")
	writeDevinSessionsDBPlaceholder(t, home)
	queryErr := errors.New("database is locked")
	stubDevinSessionQuery(t, "", queryErr)

	_, _, err := localWorkdirHost{}.devinSessionForPID(220)

	assert.ErrorIs(t, err, queryErr)
}

func TestLocalDevinSessionForPID_HomeDirectoryFailure(t *testing.T) {
	homeErr := errors.New("no home directory")
	homedir.SetFailingForTest(t, homeErr)

	_, _, err := localWorkdirHost{}.devinSessionForPID(220)

	assert.ErrorIs(t, err, homeErr)
}

func TestLocalDevinSessionForPID_ProcessListFailure(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	listErr := errors.New("ps failed")
	stubDevinProcesses(t, nil, listErr)

	_, _, err := localWorkdirHost{}.devinSessionForPID(220)

	assert.ErrorIs(t, err, listErr)
}

func TestDevinSessionCWD_RejectsAnInvalidSessionIDBeforeQuerying(t *testing.T) {
	home := t.TempDir()
	writeDevinSessionsDBPlaceholder(t, home)
	queries := stubDevinSessionQuery(t, "/workspace/user/project", nil)

	_, err := devinSessionCWD(home, "bad;id")

	require.Error(t, err)
	assert.Empty(t, *queries)
}

func TestQueryDevinSessionCWD_ReadsTheWorkingDirectory(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	createDevinSessionsDB(t, dbPath)

	cwd, err := queryDevinSessionCWD(dbPath,
		"SELECT working_directory FROM sessions WHERE id = 'persistent-boursin' AND hidden = 0 LIMIT 1")
	require.NoError(t, err)
	assert.Equal(t, "/workspace/user/project", cwd)

	cwd, err = queryDevinSessionCWD(dbPath,
		"SELECT working_directory FROM sessions WHERE id = 'hidden-session' AND hidden = 0 LIMIT 1")
	require.NoError(t, err)
	assert.Empty(t, cwd)

	cwd, err = queryDevinSessionCWD(dbPath,
		"SELECT working_directory FROM sessions WHERE id = 'spacey-session' AND hidden = 0 LIMIT 1")
	require.NoError(t, err)
	assert.Equal(t, "/workspace/user/project ", cwd)
}

func TestGetActiveWorkdir_PrefersDevinSessionCWD(t *testing.T) {
	sess := &LocalSession{pid: 100}
	home := t.TempDir()
	homedir.SetForTest(t, home)
	stubDevinProcesses(t, devinProcessTree(), nil)
	writeDevinLock(t, home, "persistent-boursin", "230\n")
	writeDevinSessionsDBPlaceholder(t, home)
	stubDevinSessionQuery(t, "/workspace/user/project", nil)

	originalGetPIDCWD := getPIDCWDFn
	t.Cleanup(func() { getPIDCWDFn = originalGetPIDCWD })
	getPIDCWDFn = func(pid int) (string, error) {
		if pid == 100 {
			return "/repo/main", nil
		}
		return "", errors.New("the session answer must make the descendant cwd fallback unnecessary")
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/workspace/user/project"}, cwds)
}
