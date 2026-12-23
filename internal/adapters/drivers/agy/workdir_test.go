package agy

import (
	"errors"
	"fmt"
	"iter"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

const (
	agyConversationA = "11111111-1111-4111-8111-111111111111"
	agyConversationB = "22222222-2222-4222-8222-222222222222"
	agyConversationC = "33333333-3333-4333-8333-333333333333"
)

type agyWorkdirHostFake struct { //nolint:govet // fieldalignment: test-only fake fields are grouped by use
	openFiles    map[int][]string
	queries      []string
	dbPath       string
	openFilesErr error
	sqliteErr    error
	fileErr      error
	dbExists     bool
	remote       bool
}

func (h *agyWorkdirHostFake) HostKey() string {
	if h.remote {
		return "ssh-test"
	}
	return ""
}

func (h *agyWorkdirHostFake) ReadProcessFiles(string, string, int) ([]ports.WorkdirHostFile, error) {
	return nil, errors.New("not used")
}

func (h *agyWorkdirHostFake) HomeSubdirFileDirs(ports.HomeSubdirFileLookup) iter.Seq[ports.WorkdirPath] {
	return func(func(ports.WorkdirPath) bool) {}
}

func (h *agyWorkdirHostFake) ListFileNames(ports.WorkdirPath, string) ([]string, error) {
	return nil, errors.New("not used")
}

func (h *agyWorkdirHostFake) CachedFileCWD(ports.WorkdirLogRead) (string, error) {
	return "", errors.New("not used")
}

func (h *agyWorkdirHostFake) OpenFiles(pid int) ([]string, error) {
	return h.openFiles[pid], h.openFilesErr
}

func (h *agyWorkdirHostFake) OpenHomeFiles(pid int, homeRoot string) ([]string, error) {
	if homeRoot != ".gemini/antigravity-cli" {
		return nil, fmt.Errorf("unexpected home root %q", homeRoot)
	}
	return h.openFiles[pid], h.openFilesErr
}

func (h *agyWorkdirHostFake) Processes() ([]ports.WorkdirProcess, error) {
	return nil, errors.New("not used")
}

func (h *agyWorkdirHostFake) ReadFile(ports.WorkdirPath) ([]byte, error) {
	return nil, errors.New("not used")
}

func (h *agyWorkdirHostFake) FileExists(ports.WorkdirPath) (bool, error) {
	return h.dbExists, h.fileErr
}

func (h *agyWorkdirHostFake) SQLiteScalar(path ports.WorkdirPath, query string) (string, error) {
	h.queries = append(h.queries, query)
	root, relative, home := path.Home()
	if !home || root != ".gemini/antigravity-cli" || relative != "conversation_summaries.db" {
		return "", fmt.Errorf("unexpected database path %q", path.String())
	}
	if h.sqliteErr != nil {
		return "", h.sqliteErr
	}
	if h.dbPath == "" {
		return "", errors.New("no sqlite fixture")
	}
	out, err := exec.Command("sqlite3", "-readonly", h.dbPath, query).Output() //nolint:gosec // this test's own database
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(string(out), "\n")
	return strings.TrimSuffix(line, "\r"), nil
}

func createAgyWorkdirDB(t *testing.T) string {
	t.Helper()
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 is not on PATH")
	}
	db := filepath.Join(t.TempDir(), "conversation_summaries.db")
	sql := "CREATE TABLE conversation_summaries (" +
		"conversation_id TEXT PRIMARY KEY, last_modified_time DATETIME NOT NULL, workspace_uris TEXT NOT NULL, " +
		"parent_conversation_id TEXT NOT NULL DEFAULT '', nesting_depth INTEGER NOT NULL DEFAULT 0);"
	insert := func(id, parent string, depth int, workspaces string) {
		sql += fmt.Sprintf(
			"INSERT INTO conversation_summaries VALUES ('%s', datetime(1790346600, 'unixepoch'), '%s', '%s', %d);",
			id, workspaces, parent, depth,
		)
	}
	insert(agyConversationA, "", 0, `["file:///workspace/user/main","file:///workspace/user/shared"]`)
	insert(
		agyConversationB, agyConversationA, 1,
		`["file:///workspace/user/child%20space","file:///workspace/user/shared"]`,
	)
	insert(agyConversationC, agyConversationB, 2, `["file:///workspace/user/nested"]`)
	insert("44444444-4444-4444-8444-444444444444", "", 0, `["file:///workspace/user/unrelated"]`)
	out, err := exec.Command(sqlite, db, sql).CombinedOutput() //nolint:gosec // this test's own database
	require.NoError(t, err, string(out))
	return db
}

func TestAgyLocateFindsTheConversationFromOpenFiles(t *testing.T) {
	for name, path := range map[string]string{
		"presence lock":   "presence/" + agyConversationA + ".lock",
		"conversation db": "conversations/" + agyConversationA + ".db",
	} {
		t.Run(name, func(t *testing.T) {
			host := &agyWorkdirHostFake{openFiles: map[int][]string{220: {"/dev/null", path}}}

			session, ok, err := (Driver{}).Locate(host, 220)

			require.NoError(t, err)
			assert.True(t, ok)
			assert.Equal(t, AgentID, session.Agent)
			assert.Equal(t, agyConversationA, session.SessionID)
			assert.Equal(t, 220, session.PID)
		})
	}
}

func TestAgyLocateAcceptsOneConversationAcrossPresenceAndDatabaseFiles(t *testing.T) {
	host := &agyWorkdirHostFake{openFiles: map[int][]string{220: {
		"conversations/" + agyConversationA + ".db",
		"presence/" + agyConversationA + ".lock",
	}}}

	session, ok, err := (Driver{}).Locate(host, 220)

	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, agyConversationA, session.SessionID)
}

func TestAgyLocateIgnoresMultipleDifferentConversations(t *testing.T) {
	for name, files := range map[string][]string{
		"two databases": {
			"conversations/" + agyConversationA + ".db",
			"conversations/" + agyConversationB + ".db",
		},
		"presence and database differ": {
			"presence/" + agyConversationA + ".lock",
			"conversations/" + agyConversationB + ".db",
		},
		"reverse fd order": {
			"conversations/" + agyConversationB + ".db",
			"conversations/" + agyConversationA + ".db",
		},
	} {
		t.Run(name, func(t *testing.T) {
			host := &agyWorkdirHostFake{openFiles: map[int][]string{220: files}}

			_, ok, err := (Driver{}).Locate(host, 220)

			require.NoError(t, err)
			assert.False(t, ok)
		})
	}
}

func TestAgyLocateIgnoresOtherAndInvalidOpenFiles(t *testing.T) {
	host := &agyWorkdirHostFake{openFiles: map[int][]string{220: {
		"/home/user/.gemini/antigravity-cli/presence/" + agyConversationA + ".lock",
		"work/repo/.gemini/antigravity-cli/presence/" + agyConversationA + ".lock",
		"presence/not-a-uuid.lock",
		"conversations/" + agyConversationA + ".db-wal",
		"presence/nested/" + agyConversationA + ".lock",
		"other/" + agyConversationA + ".lock",
		"presence/" + agyConversationA + ".lock\nforged",
		"presence.lock",
	}}}

	_, ok, err := (Driver{}).Locate(host, 220)

	require.NoError(t, err)
	assert.False(t, ok)
}

func TestAgyLocatePropagatesTheOpenFilesError(t *testing.T) {
	want := errors.New("open files failed")
	_, _, err := (Driver{}).Locate(&agyWorkdirHostFake{openFilesErr: want}, 220)
	assert.ErrorIs(t, err, want)
}

func TestAgyWorkdirsReadsTheConversationAndSubagentWorkspaces(t *testing.T) {
	for _, remote := range []bool{false, true} {
		name := "local host"
		if remote {
			name = "SSH host"
		}
		t.Run(name, func(t *testing.T) {
			host := &agyWorkdirHostFake{dbPath: createAgyWorkdirDB(t), dbExists: true, remote: remote}

			workdirs, err := (Driver{}).Workdirs(host, ports.WorkdirSession{SessionID: agyConversationA, PID: 220})

			require.NoError(t, err)
			assert.Equal(t, []string{
				"/workspace/user/main",
				"/workspace/user/shared",
				"/workspace/user/child space",
				"/workspace/user/nested",
			}, workdirs)
			require.Len(t, host.queries, 1)
			assert.Contains(t, host.queries[0], "WITH RECURSIVE")
			assert.Contains(t, host.queries[0], "char(9)")
			assert.Contains(t, host.queries[0], "'"+agyConversationA+"'")
			assert.NotContains(t, host.queries[0], "\n", "the scalar protocol asks for one output line")
		})
	}
}

func TestAgyWorkspacePathsByDepthRestoresTheRecursiveOrder(t *testing.T) {
	answer := "02" + agyConversationC + `[` + `"file:///workspace/user/nested"` + `]` + "\t" +
		"00" + agyConversationA + `[` + `"file:///workspace/user/main"` + `]` + "\t" +
		"01" + agyConversationB + `[` + `"file:///workspace/user/child"` + `]`

	assert.Equal(t,
		[]string{"/workspace/user/main", "/workspace/user/child", "/workspace/user/nested"},
		agyWorkspacePathsByDepth(answer),
	)
}

func TestAgyWorkspacePathsByDepthIgnoresMalformedRows(t *testing.T) {
	answer := strings.Join([]string{
		"short",
		"xx" + agyConversationA + `["file:///workspace/user/bad-depth"]`,
		"00" + strings.Repeat("x", 36) + `["file:///workspace/user/bad-id"]`,
		"00" + agyConversationA + `not-json`,
	}, "	")

	assert.Empty(t, agyWorkspacePathsByDepth(answer))
}

func TestAgyWorkspacePathsByDepthOrdersSameDepthByConversationID(t *testing.T) {
	answer := "01" + agyConversationC + `[` + `"file:///workspace/user/c"` + `]` + "	" +
		"01" + agyConversationB + `[` + `"file:///workspace/user/b"` + `]`

	assert.Equal(t, []string{"/workspace/user/b", "/workspace/user/c"}, agyWorkspacePathsByDepth(answer))
}

func TestAgyWorkdirsWithoutAnOpenConversationYieldsNothing(t *testing.T) {
	host := &agyWorkdirHostFake{dbExists: true, openFiles: map[int][]string{220: {"/dev/null"}}}

	workdirs, err := (Driver{}).Workdirs(host, ports.WorkdirSession{PID: 220})

	require.NoError(t, err)
	assert.Empty(t, workdirs)
	assert.Empty(t, host.queries)
}

func TestAgyWorkdirsLocateTheSessionWhenOnlyAPIDIsKnown(t *testing.T) {
	host := &agyWorkdirHostFake{
		dbPath: createAgyWorkdirDB(t), dbExists: true,
		openFiles: map[int][]string{220: {"presence/" + agyConversationA + ".lock"}},
	}

	workdirs, err := (Driver{}).Workdirs(host, ports.WorkdirSession{PID: 220})

	require.NoError(t, err)
	assert.Equal(t, "/workspace/user/main", workdirs[0])
}

func TestAgyWorkdirsDoesNotInventAProcessCWDFallback(t *testing.T) {
	host := &agyWorkdirHostFake{dbExists: false}

	workdirs, err := (Driver{}).Workdirs(host, ports.WorkdirSession{
		SessionID: agyConversationA, PID: 220, CWD: "/workspace/user/process",
	})

	require.NoError(t, err)
	assert.Empty(t, workdirs)
	assert.Empty(t, host.queries)
}

func TestAgyWorkdirsRejectsAnInvalidSessionIDBeforeQuerying(t *testing.T) {
	host := &agyWorkdirHostFake{dbExists: true}

	_, err := (Driver{}).Workdirs(host, ports.WorkdirSession{SessionID: "bad;id", PID: 220})

	assert.Error(t, err)
	assert.Empty(t, host.queries)
}

func TestAgyWorkdirsSkipsUnsafeOrNonFileURIs(t *testing.T) {
	host := &agyWorkdirHostFake{dbPath: createAgyWorkdirDB(t), dbExists: true}
	db, err := exec.LookPath("sqlite3")
	require.NoError(t, err)
	out, err := exec.Command(db, host.dbPath, //nolint:gosec // this test's own database
		"UPDATE conversation_summaries SET workspace_uris = "+
			"'[\"https://example.invalid/project\",\"file:///workspace/user/$(bad)\","+
			"\"file://remote-host/workspace/user/remote\"]' "+
			"WHERE conversation_id = '"+agyConversationA+"';"+
			"UPDATE conversation_summaries SET workspace_uris = '[]' WHERE parent_conversation_id != '';",
	).CombinedOutput()
	require.NoError(t, err, string(out))

	workdirs, err := (Driver{}).Workdirs(host, ports.WorkdirSession{
		SessionID: agyConversationA, CWD: "/workspace/user/process",
	})

	require.NoError(t, err)
	assert.Empty(t, workdirs)
}

func TestAgyWorkdirsKeepsValidJSONTabWhitespaceInsideARow(t *testing.T) {
	host := &agyWorkdirHostFake{dbPath: createAgyWorkdirDB(t), dbExists: true}
	db, err := exec.LookPath("sqlite3")
	require.NoError(t, err)
	out, err := exec.Command(db, host.dbPath, //nolint:gosec // this test's own database
		"UPDATE conversation_summaries SET workspace_uris = replace("+
			"'[\"file:///workspace/user/main\",TAB\"file:///workspace/user/tabbed\"]', 'TAB', char(9)) "+
			"WHERE conversation_id = '"+agyConversationA+"';"+
			"UPDATE conversation_summaries SET workspace_uris = '[]' WHERE parent_conversation_id != '';",
	).CombinedOutput()
	require.NoError(t, err, string(out))

	workdirs, err := (Driver{}).Workdirs(host, ports.WorkdirSession{SessionID: agyConversationA})

	require.NoError(t, err)
	assert.Equal(t, []string{"/workspace/user/main", "/workspace/user/tabbed"}, workdirs)
}

func TestAgyWorkdirsIgnoresAForgedContinuationRow(t *testing.T) {
	host := &agyWorkdirHostFake{dbPath: createAgyWorkdirDB(t), dbExists: true}
	db, err := exec.LookPath("sqlite3")
	require.NoError(t, err)
	out, err := exec.Command(db, host.dbPath, //nolint:gosec // this test's own database
		"UPDATE conversation_summaries SET workspace_uris = replace("+
			"'[\"file:///workspace/user/real\"]TAB00"+agyConversationB+
			"[\"file:///workspace/user/injected\"]', 'TAB', char(9)) "+
			"WHERE conversation_id = '"+agyConversationA+"';"+
			"UPDATE conversation_summaries SET workspace_uris = '[]' WHERE parent_conversation_id != '';",
	).CombinedOutput()
	require.NoError(t, err, string(out))

	workdirs, err := (Driver{}).Workdirs(host, ports.WorkdirSession{SessionID: agyConversationA})

	require.NoError(t, err)
	assert.NotContains(t, workdirs, "/workspace/user/injected")
}

func TestAgyWorkdirsTreatsMissingSQLiteAsNoRecordedWorkspaces(t *testing.T) {
	host := &agyWorkdirHostFake{dbExists: true, sqliteErr: exec.ErrNotFound}

	workdirs, err := (Driver{}).Workdirs(host, ports.WorkdirSession{
		SessionID: agyConversationA, CWD: "/workspace/user/process",
	})

	require.NoError(t, err)
	assert.Empty(t, workdirs)
}

func TestAgyWorkdirsPropagatesAFileExistsOrSQLiteFailure(t *testing.T) {
	want := errors.New("sqlite failed")
	host := &agyWorkdirHostFake{dbExists: true, sqliteErr: want}

	_, err := (Driver{}).Workdirs(host, ports.WorkdirSession{SessionID: agyConversationA})
	assert.ErrorIs(t, err, want)

	want = errors.New("stat failed")
	host = &agyWorkdirHostFake{fileErr: want}
	_, err = (Driver{}).Workdirs(host, ports.WorkdirSession{SessionID: agyConversationA})
	assert.ErrorIs(t, err, want)
}
