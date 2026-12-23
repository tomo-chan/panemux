package session

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/homedir"
	"panemux/internal/ports"
)

func createWorkdirTestSQLiteDB(t *testing.T, dbPath string) {
	t.Helper()
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 is not on PATH")
	}
	out, err := exec.Command(sqlite, dbPath, //nolint:gosec // this test's own database
		"CREATE TABLE sessions (id TEXT PRIMARY KEY, working_directory TEXT NOT NULL, hidden INTEGER NOT NULL DEFAULT 0);"+
			"INSERT INTO sessions VALUES ('persistent-boursin', '/workspace/user/project', 0);"+
			"INSERT INTO sessions VALUES ('hidden-session', '/workspace/user/hidden', 1);"+
			"INSERT INTO sessions VALUES ('spacey-session', '/workspace/user/project ', 0);"+
			"CREATE TABLE scalar_rows (value TEXT NOT NULL);"+
			"INSERT INTO scalar_rows VALUES ('first'), ('second');",
	).CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestLocalWorkdirHostSQLiteScalarReadsTheWorkingDirectory(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	createWorkdirTestSQLiteDB(t, dbPath)
	path := ports.AbsoluteWorkdirPath(dbPath)

	query := func(id string) string {
		return "SELECT working_directory FROM sessions WHERE id = '" + id + "' AND hidden = 0 LIMIT 1"
	}

	cwd, err := (localWorkdirHost{}).SQLiteScalar(path, query("persistent-boursin"))
	require.NoError(t, err)
	assert.Equal(t, "/workspace/user/project", cwd)

	cwd, err = (localWorkdirHost{}).SQLiteScalar(path, query("hidden-session"))
	require.NoError(t, err)
	assert.Empty(t, cwd)

	cwd, err = (localWorkdirHost{}).SQLiteScalar(path, query("spacey-session"))
	require.NoError(t, err)
	assert.Equal(t, "/workspace/user/project ", cwd)
}

func TestLocalWorkdirHostSQLiteScalarReturnsOnlyTheFirstLine(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	createWorkdirTestSQLiteDB(t, dbPath)

	got, err := (localWorkdirHost{}).SQLiteScalar(
		ports.AbsoluteWorkdirPath(dbPath),
		"SELECT value FROM scalar_rows ORDER BY value",
	)
	require.NoError(t, err)
	assert.Equal(t, "first", got)
}

func TestLocalWorkdirHostSQLiteScalarTrimsACRLFLineEnding(t *testing.T) {
	bin := t.TempDir()
	//nolint:gosec // G306: executable sqlite3 fixture
	require.NoError(t, os.WriteFile(
		filepath.Join(bin, "sqlite3"),
		[]byte("#!/bin/sh\nprintf 'first\\015\\nsecond\\015\\n'\n"),
		0o700,
	))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	got, err := (localWorkdirHost{}).SQLiteScalar(
		ports.AbsoluteWorkdirPath("/workspace/user/project/sessions.db"),
		"SELECT 1",
	)
	require.NoError(t, err)
	assert.Equal(t, "first", got)
}

func TestLocalWorkdirHostFileExists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	exists, err := (localWorkdirHost{}).FileExists(ports.AbsoluteWorkdirPath(path))
	require.NoError(t, err)
	assert.False(t, exists)

	require.NoError(t, os.WriteFile(path, []byte("x"), 0600))
	exists, err = (localWorkdirHost{}).FileExists(ports.AbsoluteWorkdirPath(path))
	require.NoError(t, err)
	assert.True(t, exists)
}

func TestLocalWorkdirHostSQLiteScalarReportsMissingSQLite(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	_, err := (localWorkdirHost{}).SQLiteScalar(
		ports.AbsoluteWorkdirPath(filepath.Join(t.TempDir(), "sessions.db")),
		"SELECT 1",
	)

	assert.ErrorIs(t, err, exec.ErrNotFound)
}

func TestLocalWorkdirHostOpenHomeFilesAnchorsTheRealHomeAndDropsControlPaths(t *testing.T) {
	home := t.TempDir()
	reportedHome, err := filepath.EvalSymlinks(home)
	require.NoError(t, err)
	homedir.SetForTest(t, home)
	previous := openHomeFilePathsForPIDFn
	openHomeFilePathsForPIDFn = func(int) ([]string, error) {
		return []string{
			filepath.Join(reportedHome, ".gemini/antigravity-cli/presence/11111111-1111-4111-8111-111111111111.lock"),
			filepath.Join(reportedHome, ".gemini/antigravity-cli/conversations/11111111-1111-4111-8111-111111111111.db"),
			filepath.Join(reportedHome, "work/repo/.gemini/antigravity-cli/presence/22222222-2222-4222-8222-222222222222.lock"),
			filepath.Join(reportedHome, ".gemini/antigravity-cli-other/presence/33333333-3333-4333-8333-333333333333.lock"),
			filepath.Join(reportedHome, ".gemini/antigravity-cli/presence/nested/44444444-4444-4444-8444-444444444444.lock"),
			filepath.Join(reportedHome, ".gemini/antigravity-cli/presence/bad\nname.lock"),
		}, nil
	}
	t.Cleanup(func() { openHomeFilePathsForPIDFn = previous })

	got, err := (localWorkdirHost{}).OpenHomeFiles(220, ".gemini/antigravity-cli")

	require.NoError(t, err)
	assert.Equal(t, []string{
		"presence/11111111-1111-4111-8111-111111111111.lock",
		"conversations/11111111-1111-4111-8111-111111111111.db",
		"presence/nested/44444444-4444-4444-8444-444444444444.lock",
	}, got)
}

func TestLocalWorkdirHostOpenHomeFilesAnchorsTheResolvedHome(t *testing.T) {
	realHome, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	linkHome := filepath.Join(t.TempDir(), "home-link")
	require.NoError(t, os.Symlink(realHome, linkHome))
	homedir.SetForTest(t, linkHome)
	previous := openHomeFilePathsForPIDFn
	openHomeFilePathsForPIDFn = func(int) ([]string, error) {
		return []string{
			filepath.Join(realHome, ".gemini/antigravity-cli/presence/11111111-1111-4111-8111-111111111111.lock"),
		}, nil
	}
	t.Cleanup(func() { openHomeFilePathsForPIDFn = previous })

	got, err := (localWorkdirHost{}).OpenHomeFiles(220, ".gemini/antigravity-cli")

	require.NoError(t, err)
	assert.Equal(t, []string{"presence/11111111-1111-4111-8111-111111111111.lock"}, got)
}

func TestLocalWorkdirHostOpenHomeFilesPropagatesAHomeLookupFailure(t *testing.T) {
	sentinel := errors.New("no home")
	homedir.SetFailingForTest(t, sentinel)

	_, err := (localWorkdirHost{}).OpenHomeFiles(220, ".gemini/antigravity-cli")

	assert.ErrorIs(t, err, sentinel)
}

func TestLocalWorkdirHostOpenHomeFilesPropagatesACanonicalHomeFailure(t *testing.T) {
	homedir.SetForTest(t, filepath.Join(t.TempDir(), "missing-home"))
	previous := openHomeFilePathsForPIDFn
	openHomeFilePathsForPIDFn = func(int) ([]string, error) {
		t.Fatal("open files must not be inspected when the home cannot be canonicalized")
		return nil, nil
	}
	t.Cleanup(func() { openHomeFilePathsForPIDFn = previous })

	_, err := (localWorkdirHost{}).OpenHomeFiles(220, ".gemini/antigravity-cli")

	assert.Error(t, err)
}

func TestLocalWorkdirHostOpenHomeFilesPropagatesAnOpenFileLookupFailure(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	sentinel := errors.New("open files failed")
	previous := openHomeFilePathsForPIDFn
	openHomeFilePathsForPIDFn = func(int) ([]string, error) { return nil, sentinel }
	t.Cleanup(func() { openHomeFilePathsForPIDFn = previous })

	_, err := (localWorkdirHost{}).OpenHomeFiles(220, ".gemini/antigravity-cli")

	assert.ErrorIs(t, err, sentinel)
}

func TestLocalWorkdirHostOpenHomeFilesRejectsAnUnsafeRoot(t *testing.T) {
	_, err := (localWorkdirHost{}).OpenHomeFiles(220, "../outside")
	assert.Error(t, err)
}

func TestLocalWorkdirPathJoinsTheRelativePart(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)

	rootOnly, err := localWorkdirPath(ports.HomeWorkdirPath(".claude/projects", ""))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".claude", "projects"), rootOnly)

	withRelative, err := localWorkdirPath(ports.HomeWorkdirPath(".claude/projects", "encoded/session.jsonl"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".claude", "projects", "encoded", "session.jsonl"), withRelative)
}
