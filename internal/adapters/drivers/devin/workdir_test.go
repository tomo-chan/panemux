package devin

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"iter"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"panemux/internal/ports"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDevinWorkdirLookupScriptMatchesThePreMoveBytes(t *testing.T) {
	script := fmt.Sprintf(devinWorkdirLookupScript, 220)
	const want = "62dfe6daf43bdd56ca8815e49d5371277f7b8e974f0280f8999ce34fcb275f28"
	if hash := fmt.Sprintf("%x", sha256.Sum256([]byte(script))); hash != want {
		t.Errorf("workdir lookup script hash %s, want the pre-move %s (length %d)", hash, want, len(script))
	}
}

func TestParseDevinSessionAnswer(t *testing.T) {
	for name, tt := range map[string]struct {
		wantSession string
		wantCWD     string
		output      string
	}{
		"session and cwd": {
			"persistent-boursin", "/workspace/user/project", "persistent-boursin\t/workspace/user/project\n",
		},
		"session without cwd": {"persistent-boursin", "", "persistent-boursin\t\n"},
		"no session":          {"", "", "\t\n"},
	} {
		t.Run(name, func(t *testing.T) {
			sessionID, cwd, err := parseDevinSessionAnswer([]byte(tt.output))

			require.NoError(t, err)
			assert.Equal(t, tt.wantSession, sessionID)
			assert.Equal(t, tt.wantCWD, cwd)
		})
	}
}

func TestParseDevinSessionAnswerRejectsMalformedOrInvalidAnswers(t *testing.T) {
	for name, output := range map[string]string{
		"empty output":           "",
		"missing the separator":  "persistent-boursin\n",
		"extra output":           "noise\npersistent-boursin\t/workspace/user/project\n",
		"trailing blank line":    "persistent-boursin\t/workspace/user/project\n\n",
		"extra blank no session": "\t\n\n",
		"invalid session id":     "bad;id\t/workspace/user/project\n",
		"cwd without a session":  "\t/workspace/user/project\n",
		"relative cwd":           "persistent-boursin\tworkspace/user/project\n",
		"shell metachar cwd":     "persistent-boursin\t/workspace/user/$(project)\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := parseDevinSessionAnswer([]byte(output))
			assert.Error(t, err)
		})
	}
}

func writeWorkdirDevinLock(t *testing.T, home, sessionID, content string) {
	t.Helper()
	dir := filepath.Join(home, ".local", "share", "devin", "cli", "session_locks")
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, sessionID+".lock"), []byte(content), 0600))
}

func createWorkdirDevinSessionsDB(t *testing.T, dbPath string) {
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

func replaceWorkdirEnvironment(overrides map[string]string) []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if _, replace := overrides[key]; !replace {
			env = append(env, entry)
		}
	}
	for key, value := range overrides {
		env = append(env, key+"="+value)
	}
	return env
}

func writeWorkdirFakePS(t *testing.T, bin string) {
	t.Helper()
	psPath := filepath.Join(bin, "ps")
	psScript := "#!/bin/sh\nprintf '%s\\n' '100 1' '220 100' '230 220'\n"
	require.NoError(t, os.WriteFile(psPath, []byte(psScript), 0755)) //nolint:gosec // G306: executable fixture
}

func runDevinWorkdirLookupScript(t *testing.T, home, bin string) string {
	t.Helper()
	script := fmt.Sprintf(devinWorkdirLookupScript, 220)
	cmd := exec.Command("sh", "-c", script) //nolint:gosec // fixed script with a numeric pid in a test subprocess
	cmd.Env = replaceWorkdirEnvironment(map[string]string{
		"HOME": home,
		"PATH": bin + string(os.PathListSeparator) + os.Getenv("PATH"),
	})
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return string(out)
}

func TestDevinWorkdirLookupScript_FindsDescendantLockAndQueriesSQLite(t *testing.T) {
	home := t.TempDir()
	writeWorkdirDevinLock(t, home, "persistent-boursin", "230\n")
	dbDir := filepath.Join(home, ".local", "share", "devin", "cli")
	require.NoError(t, os.MkdirAll(dbDir, 0700))
	createWorkdirDevinSessionsDB(t, filepath.Join(dbDir, "sessions.db"))

	bin := t.TempDir()
	writeWorkdirFakePS(t, bin)

	assert.Equal(t, "persistent-boursin\t/workspace/user/project\n", runDevinWorkdirLookupScript(t, home, bin))
}

func TestDevinWorkdirLookupScript_DropsAWorkingDirectoryItCannotRepresent(t *testing.T) {
	home := t.TempDir()
	writeWorkdirDevinLock(t, home, "persistent-boursin", "230\n")
	dbDir := filepath.Join(home, ".local", "share", "devin", "cli")
	require.NoError(t, os.MkdirAll(dbDir, 0700))
	db := filepath.Join(dbDir, "sessions.db")
	createWorkdirDevinSessionsDB(t, db)

	sqlite, err := exec.LookPath("sqlite3")
	require.NoError(t, err)
	out, err := exec.Command(sqlite, db,
		"UPDATE sessions SET working_directory = '/workspace/user/project' || char(10) || 'evil' "+
			"WHERE id = 'persistent-boursin'").CombinedOutput() //nolint:gosec // this test's own database
	require.NoError(t, err, string(out))

	bin := t.TempDir()
	writeWorkdirFakePS(t, bin)

	assert.Equal(t, "persistent-boursin\t\n", runDevinWorkdirLookupScript(t, home, bin))
}

func TestDevinWorkdirLookupScript_RejectsInvalidSessionIDFilenames(t *testing.T) {
	home := t.TempDir()
	writeWorkdirDevinLock(t, home, "bad;id", "230\n")
	writeWorkdirDevinLock(t, home, strings.Repeat("a", 129), "230\n")

	bin := t.TempDir()
	writeWorkdirFakePS(t, bin)

	assert.Equal(t, "\t\n", runDevinWorkdirLookupScript(t, home, bin))
}

type workdirHostFake struct {
	processErr         error
	sqliteErr          error
	listErr            error
	fileExistsErr      error
	locks              map[string]string
	cwd                string
	queries            []string
	processes          []ports.WorkdirProcess
	dbExists           bool
	includeMissingLock bool
}

func (h *workdirHostFake) HostKey() string { return "" }

func (h *workdirHostFake) ReadProcessFiles(string, string, int) ([]ports.WorkdirHostFile, error) {
	return nil, errors.New("not used")
}

func (h *workdirHostFake) HomeSubdirFileDirs(ports.HomeSubdirFileLookup) iter.Seq[ports.WorkdirPath] {
	return func(func(ports.WorkdirPath) bool) {}
}

func (h *workdirHostFake) ListFileNames(dir ports.WorkdirPath, suffix string) ([]string, error) {
	root, _, home := dir.Home()
	if !home || root != ".local/share/devin/cli/session_locks" {
		return nil, nil
	}
	if h.listErr != nil {
		return nil, h.listErr
	}
	names := make([]string, 0, len(h.locks)+1)
	for sessionID := range h.locks {
		names = append(names, sessionID+suffix)
	}
	if h.includeMissingLock {
		names = append(names, "missing-session"+suffix)
	}
	sort.Strings(names)
	return names, nil
}

func (h *workdirHostFake) CachedFileCWD(ports.WorkdirLogRead) (string, error) {
	return "", errors.New("not used")
}

func (h *workdirHostFake) OpenFiles(int) ([]string, error) { return nil, errors.New("not used") }

func (h *workdirHostFake) OpenHomeFiles(int, string) ([]string, error) {
	return nil, errors.New("not used")
}

func (h *workdirHostFake) Processes() ([]ports.WorkdirProcess, error) {
	return h.processes, h.processErr
}

func (h *workdirHostFake) ReadFile(path ports.WorkdirPath) ([]byte, error) {
	_, relative, home := path.Home()
	if !home {
		return nil, errors.New("not a lock path")
	}
	content, ok := h.locks[strings.TrimSuffix(relative, ".lock")]
	if !ok {
		return nil, errors.New("missing lock")
	}
	return []byte(content), nil
}

func (h *workdirHostFake) FileExists(ports.WorkdirPath) (bool, error) {
	return h.dbExists, h.fileExistsErr
}

func (h *workdirHostFake) SQLiteScalar(_ ports.WorkdirPath, query string) (string, error) {
	h.queries = append(h.queries, query)
	return h.cwd, h.sqliteErr
}

type workdirSQLiteHostFake struct {
	dbPath string
	workdirHostFake
}

func (h *workdirSQLiteHostFake) SQLiteScalar(_ ports.WorkdirPath, query string) (string, error) {
	h.queries = append(h.queries, query)
	out, err := exec.Command("sqlite3", "-readonly", h.dbPath, query).Output() //nolint:gosec // this test's own database
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(string(out), "\n")
	return strings.TrimSuffix(line, "\r"), nil
}

func devinWorkdirProcessTree() []ports.WorkdirProcess {
	return []ports.WorkdirProcess{
		{PID: 110, PPID: 100},
		{PID: 220, PPID: 110},
		{PID: 230, PPID: 220},
	}
}

func TestLocalDevinWorkdirLookupFindsDirectPIDLock(t *testing.T) {
	h := &workdirHostFake{
		locks: map[string]string{"persistent-boursin": "220\n"}, processes: devinWorkdirProcessTree(),
		dbExists: true, cwd: "/workspace/user/project",
	}

	sessionID, cwd, err := devinSessionForPID(h, 220)

	require.NoError(t, err)
	assert.Equal(t, "persistent-boursin", sessionID)
	assert.Equal(t, "/workspace/user/project", cwd)
	require.Len(t, h.queries, 1)
	assert.Equal(t,
		"SELECT working_directory FROM sessions WHERE id = 'persistent-boursin' AND hidden = 0"+
			" AND instr(working_directory, char(10)) = 0 AND instr(working_directory, char(13)) = 0 LIMIT 1",
		h.queries[0],
	)
}

func TestLocalDevinWorkdirLookupDropsAWorkingDirectoryItCannotRepresent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	createWorkdirDevinSessionsDB(t, dbPath)
	sqlite, err := exec.LookPath("sqlite3")
	require.NoError(t, err)
	out, err := exec.Command(sqlite, dbPath,
		"UPDATE sessions SET working_directory = '/workspace/user/project' || char(10) || 'evil' "+
			"WHERE id = 'persistent-boursin'").CombinedOutput() //nolint:gosec // this test's own database
	require.NoError(t, err, string(out))
	h := &workdirSQLiteHostFake{
		workdirHostFake: workdirHostFake{
			locks: map[string]string{"persistent-boursin": "220\n"}, processes: devinWorkdirProcessTree(),
			dbExists: true,
		},
		dbPath: dbPath,
	}

	sessionID, cwd, err := devinSessionForPID(h, 220)

	require.NoError(t, err)
	assert.Equal(t, "persistent-boursin", sessionID)
	assert.Empty(t, cwd)
}

func TestLocalDevinWorkdirLookupFindsDescendantAcpPIDLock(t *testing.T) {
	h := &workdirHostFake{
		locks: map[string]string{"persistent-boursin": "230\n"}, processes: devinWorkdirProcessTree(),
		dbExists: true, cwd: "/workspace/user/project",
	}

	sessionID, cwd, err := devinSessionForPID(h, 220)

	require.NoError(t, err)
	assert.Equal(t, "persistent-boursin", sessionID)
	assert.Equal(t, "/workspace/user/project", cwd)
	assert.Len(t, h.queries, 1)
}

func TestLocalDevinWorkdirLookupIgnoresUnusableLocks(t *testing.T) {
	h := &workdirHostFake{
		locks: map[string]string{
			"-leading-hyphen": "220\n", "_leading-underscore": "220\n", ".hidden": "220\n",
			"bad;id": "220\n", "bad.id": "220\n", strings.Repeat("a", 129): "220\n",
			"malformed-session": "not-a-pid\n", "other-session": "999\n",
		},
		processes: devinWorkdirProcessTree(),
	}

	sessionID, cwd, err := devinSessionForPID(h, 220)

	require.NoError(t, err)
	assert.Empty(t, sessionID)
	assert.Empty(t, cwd)
	assert.Empty(t, h.queries)
}

func TestLocalDevinWorkdirLookupMissingDatabaseKeepsTheSessionID(t *testing.T) {
	h := &workdirHostFake{
		locks: map[string]string{"persistent-boursin": "220\n"}, processes: devinWorkdirProcessTree(),
		cwd: "/workspace/user/project",
	}

	sessionID, cwd, err := devinSessionForPID(h, 220)

	require.NoError(t, err)
	assert.Equal(t, "persistent-boursin", sessionID)
	assert.Empty(t, cwd)
	assert.Empty(t, h.queries, "a missing sessions.db is not queried")
}

func TestLocalDevinWorkdirLookupMissingSQLiteKeepsTheSessionID(t *testing.T) {
	h := &workdirHostFake{
		locks: map[string]string{"persistent-boursin": "220\n"}, processes: devinWorkdirProcessTree(),
		dbExists: true, sqliteErr: fmt.Errorf("run sqlite3: %w", exec.ErrNotFound),
	}

	sessionID, cwd, err := devinSessionForPID(h, 220)

	require.NoError(t, err)
	assert.Equal(t, "persistent-boursin", sessionID)
	assert.Empty(t, cwd)
}

func TestLocalDevinWorkdirLookupPropagatesAQueryFailure(t *testing.T) {
	queryErr := errors.New("database is locked")
	h := &workdirHostFake{
		locks: map[string]string{"persistent-boursin": "220\n"}, processes: devinWorkdirProcessTree(),
		dbExists: true, sqliteErr: queryErr,
	}

	_, _, err := devinSessionForPID(h, 220)

	assert.ErrorIs(t, err, queryErr)
}

func TestLocalDevinWorkdirLookupProcessListFailure(t *testing.T) {
	listErr := errors.New("ps failed")
	h := &workdirHostFake{processErr: listErr}

	_, _, err := devinSessionForPID(h, 220)

	assert.ErrorIs(t, err, listErr)
}

type workdirRemoteHostFake struct {
	out    []byte
	err    error
	script string
	workdirHostFake
}

func (h *workdirRemoteHostFake) RunWorkdirScript(script string) ([]byte, error) {
	h.script = script
	return h.out, h.err
}

func TestDevinWorkdirLocate(t *testing.T) {
	t.Run("returns the located session", func(t *testing.T) {
		h := &workdirHostFake{
			locks: map[string]string{"persistent-boursin": "220\n"}, processes: devinWorkdirProcessTree(),
			dbExists: true, cwd: "/workspace/user/project",
		}

		session, ok, err := (Driver{}).Locate(h, 220)

		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, AgentID, session.Agent)
		assert.Equal(t, "persistent-boursin", session.SessionID)
		assert.Equal(t, 220, session.PID)
		assert.Equal(t, "/workspace/user/project", session.CWD)
	})

	t.Run("reports no session when the lookup finds nothing", func(t *testing.T) {
		h := &workdirHostFake{processes: devinWorkdirProcessTree()}

		_, ok, err := (Driver{}).Locate(h, 220)

		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("preserves the lookup error", func(t *testing.T) {
		listErr := errors.New("ps failed")
		h := &workdirHostFake{processErr: listErr}

		_, _, err := (Driver{}).Locate(h, 220)

		assert.ErrorIs(t, err, listErr)
	})
}

func TestDevinWorkdirWorkdirs(t *testing.T) {
	t.Run("uses the session working directory it already has", func(t *testing.T) {
		cwds, err := (Driver{}).Workdirs(&workdirHostFake{}, ports.WorkdirSession{CWD: "/workspace/user/project"})

		require.NoError(t, err)
		assert.Equal(t, []string{"/workspace/user/project"}, cwds)
	})

	t.Run("locates the session when the task did not record its working directory", func(t *testing.T) {
		h := &workdirHostFake{
			locks: map[string]string{"persistent-boursin": "220\n"}, processes: devinWorkdirProcessTree(),
			dbExists: true, cwd: "/workspace/user/project",
		}

		cwds, err := (Driver{}).Workdirs(h, ports.WorkdirSession{PID: 220})

		require.NoError(t, err)
		assert.Equal(t, []string{"/workspace/user/project"}, cwds)
	})

	t.Run("returns nothing when no session can be located", func(t *testing.T) {
		cwds, err := (Driver{}).Workdirs(
			&workdirHostFake{processes: devinWorkdirProcessTree()}, ports.WorkdirSession{PID: 220},
		)

		require.NoError(t, err)
		assert.Empty(t, cwds)
	})

	t.Run("preserves the locate error", func(t *testing.T) {
		listErr := errors.New("ps failed")

		cwds, err := (Driver{}).Workdirs(&workdirHostFake{processErr: listErr}, ports.WorkdirSession{PID: 220})

		assert.ErrorIs(t, err, listErr)
		assert.Empty(t, cwds)
	})

	t.Run("returns nothing when the located session has no recorded working directory", func(t *testing.T) {
		h := &workdirHostFake{
			locks: map[string]string{"persistent-boursin": "220\n"}, processes: devinWorkdirProcessTree(),
		}

		cwds, err := (Driver{}).Workdirs(h, ports.WorkdirSession{PID: 220})

		require.NoError(t, err)
		assert.Empty(t, cwds)
	})
}

func TestRemoteDevinWorkdirLookupUsesTheCompositeScript(t *testing.T) {
	h := &workdirRemoteHostFake{out: []byte("persistent-boursin\t/workspace/user/project\n")}

	sessionID, cwd, err := devinSessionForPID(h, 220)

	require.NoError(t, err)
	assert.Equal(t, "persistent-boursin", sessionID)
	assert.Equal(t, "/workspace/user/project", cwd)
	assert.Equal(t, fmt.Sprintf(devinWorkdirLookupScript, 220), h.script)
}

func TestRemoteDevinWorkdirLookupPreservesTheScriptError(t *testing.T) {
	scriptErr := errors.New("ssh failed")
	h := &workdirRemoteHostFake{err: scriptErr}

	_, _, err := devinSessionForPID(h, 220)

	assert.ErrorIs(t, err, scriptErr)
}

func TestLocalDevinWorkdirLookupPreservesTheLockListingError(t *testing.T) {
	listErr := errors.New("lock directory unreadable")
	h := &workdirHostFake{processes: devinWorkdirProcessTree(), listErr: listErr}

	_, _, err := devinSessionForPID(h, 220)

	assert.ErrorIs(t, err, listErr)
}

func TestLocalDevinWorkdirLookupIgnoresAnUnreadableLock(t *testing.T) {
	h := &workdirHostFake{
		locks: map[string]string{"persistent-boursin": "220\n"}, processes: devinWorkdirProcessTree(),
		dbExists: true, cwd: "/workspace/user/project", includeMissingLock: true,
	}

	sessionID, cwd, err := devinSessionForPID(h, 220)

	require.NoError(t, err)
	assert.Equal(t, "persistent-boursin", sessionID)
	assert.Equal(t, "/workspace/user/project", cwd)
}

func TestDevinSessionCWDRejectsAnInvalidSessionIDBeforeQuerying(t *testing.T) {
	h := &workdirHostFake{dbExists: true}

	_, err := devinSessionCWD(h, "bad;id")

	assert.EqualError(t, err, "invalid devin session ID")
	assert.Empty(t, h.queries)
}

func TestDevinSessionCWDPreservesTheDatabaseStatError(t *testing.T) {
	statErr := errors.New("stat failed")
	h := &workdirHostFake{fileExistsErr: statErr}

	_, err := devinSessionCWD(h, "persistent-boursin")

	assert.ErrorIs(t, err, statErr)
}
