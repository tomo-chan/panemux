package tasks

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	"panemux/internal/homedir"
	"panemux/internal/ports"
)

const (
	devinSessionA = "persistent-boursin"
	devinSessionB = "finished-cheddar"
)

func devinProcess(pid, ppid int, command string) process {
	return process{PID: pid, PPID: ppid, Command: command}
}

// devinFixture is a host with one interactive devin (pid 220) and its
// `devin acp` child (pid 230), both under the shell of a tmux pane.
func devinFixture() fixtureRaw {
	return fixtureRaw{
		Now: hostNow,
		Processes: []process{
			{PID: 30, PPID: 1, Command: "bash"},
			devinProcess(220, 30, "/usr/local/bin/devin"),
			devinProcess(230, 220, "devin acp"),
		},
		TmuxPanes:   []tmuxPane{{PanePID: 30, Session: "task-c810dc23"}},
		ProcessCWDs: map[int]string{220: "/workspace/user/process-cwd"},
	}
}

func devinLockRow(pid int, sessionID string, createdAt, lastActivityAt int64, cwd string) devinLock {
	return devinLock{
		PID: pid, SessionID: sessionID, CreatedAt: createdAt, LastActivityAt: lastActivityAt, CWD: cwd,
	}
}

func devinSessionRow(sessionID string, createdAt, lastActivityAt int64, cwd string) devinSession {
	return devinSession{SessionID: sessionID, CreatedAt: createdAt, LastActivityAt: lastActivityAt, CWD: cwd}
}

func devinLockLine(
	pid, sessionID, createdAt, lastActivityAt, maxMessageCreatedAt, maxMessageRowID, mainChainID, cwd string,
) string {
	return strings.Join([]string{
		pid, sessionID, createdAt, lastActivityAt, maxMessageCreatedAt, maxMessageRowID, mainChainID, cwd,
	}, "\t")
}

func devinSessionLine(
	lastActivityAt, sessionID, createdAt, maxMessageCreatedAt, maxMessageRowID, mainChainID, cwd string,
) string {
	return strings.Join([]string{
		lastActivityAt, sessionID, createdAt, maxMessageCreatedAt, maxMessageRowID, mainChainID, cwd,
	}, "\t")
}

func devinUnix(value int64) string { return strconv.FormatInt(value, 10) }

// The devin/locks rows carry pid, session ID, created_at, last_activity_at,
// maximum message created_at, maximum message row_id, main_chain_id and
// working directory, tab-separated in that order; devin/sessions drops only
// the pid. Both clocks are Unix seconds on the host.
func TestParseCollectOutput_ReadsTheDevinSections(t *testing.T) {
	out := fullOutput(
		"::panemux-tasks v2",
		"::now 1790346631",
		"::section devin/locks",
		devinLockLine(
			"220", "persistent-boursin", "1790340000", "1790346600", "1790346650", "42", "42",
			"/workspace/user/project\tnested",
		),
		devinLockLine("230", "plain-id", "", "", "", "", "", ""),
		"::section devin/sessions",
		devinSessionLine(
			"1790346600", "persistent-boursin", "1790340000", "1790346650", "42", "42",
			"/workspace/user/project\tnested",
		),
		devinSessionLine("1790340000", "finished-cheddar", "1790330000", "0", "0", "0", ""),
		"::end",
	)

	raw, err := parseCollectOutput(out, collectPlan.full)
	require.NoError(t, err)

	assert.Equal(t, []devinLock{
		{PID: 220, SessionID: "persistent-boursin", CreatedAt: 1790340000, LastActivityAt: 1790346600,
			MaxMessageCreatedAt: 1790346650, MaxMessageRowID: 42, MainChainID: 42, CWD: "/workspace/user/project\tnested"},
		{PID: 230, SessionID: "plain-id"},
	}, devinOf(raw).Locks)
	assert.Equal(t, []devinSession{
		{SessionID: "persistent-boursin", CreatedAt: 1790340000, LastActivityAt: 1790346600,
			MaxMessageCreatedAt: 1790346650, MaxMessageRowID: 42, MainChainID: 42, CWD: "/workspace/user/project\tnested"},
		{SessionID: "finished-cheddar", CreatedAt: 1790330000, LastActivityAt: 1790340000},
	}, devinOf(raw).Sessions)
}

// Rows that are not in the sections' shape, whose PID or timestamps are not
// integers, or whose session ID is outside Devin CLI's slug shape are not
// interpreted. A session ID is validated before it can become part of a task
// ID or a resume argument.
func TestParseCollectOutput_SkipsMalformedDevinRows(t *testing.T) {
	longID := strings.Repeat("a", 129)
	lines := []string{
		"::panemux-tasks v2",
		"::now 5",
		"::section devin/locks",
		devinLockLine("x", "persistent-boursin", "1", "2", "0", "0", "0", "/workspace/user/project"),
		devinLockLine("0", "persistent-boursin", "1", "2", "0", "0", "0", "/workspace/user/project"),
		"220\tpersistent-boursin",
		devinLockLine("220", "", "1", "2", "0", "0", "0", "/workspace/user/project"),
		devinLockLine("220", "-leading", "1", "2", "0", "0", "0", "/workspace/user/project"),
		devinLockLine("220", "_leading", "1", "2", "0", "0", "0", "/workspace/user/project"),
		devinLockLine("220", "bad;id", "1", "2", "0", "0", "0", "/workspace/user/project"),
		devinLockLine("220", longID, "1", "2", "0", "0", "0", "/workspace/user/project"),
		devinLockLine("220", "persistent-boursin", "nope", "2", "0", "0", "0", "/workspace/user/project"),
		devinLockLine("220", "persistent-boursin", "1", "nope", "0", "0", "0", "/workspace/user/project"),
		devinLockLine("220", "persistent-boursin", "1", "2", "nope", "0", "0", "/workspace/user/project"),
		devinLockLine("220", "persistent-boursin", "1", "2", "0", "nope", "0", "/workspace/user/project"),
		devinLockLine("220", "persistent-boursin", "1", "2", "0", "0", "nope", "/workspace/user/project"),
		devinLockLine("220", "persistent-boursin", "1", "2", "-1", "0", "0", "/workspace/user/project"),
		devinLockLine("220", "persistent-boursin", "1", "2", "0", "-1", "0", "/workspace/user/project"),
		devinLockLine("220", "persistent-boursin", "1", "2", "0", "0", "-1", "/workspace/user/project"),
		"::section devin/sessions",
		devinSessionLine("nope", "persistent-boursin", "1", "0", "0", "0", "/workspace/user/project"),
		devinSessionLine("", "persistent-boursin", "1", "0", "0", "0", "/workspace/user/project"),
		devinSessionLine("2", "persistent-boursin", "", "0", "0", "0", "/workspace/user/project"),
		"2\tpersistent-boursin",
		devinSessionLine("2", "", "1", "0", "0", "0", "/workspace/user/project"),
		devinSessionLine("2", "-leading", "1", "0", "0", "0", "/workspace/user/project"),
		devinSessionLine("2", "bad;id", "1", "0", "0", "0", "/workspace/user/project"),
		devinSessionLine("2", longID, "1", "0", "0", "0", "/workspace/user/project"),
		devinSessionLine("2", "persistent-boursin", "nope", "0", "0", "0", "/workspace/user/project"),
		devinSessionLine("2", "persistent-boursin", "1", "nope", "0", "0", "/workspace/user/project"),
		devinSessionLine("2", "persistent-boursin", "1", "0", "nope", "0", "/workspace/user/project"),
		devinSessionLine("2", "persistent-boursin", "1", "0", "0", "nope", "/workspace/user/project"),
		devinSessionLine("2", "persistent-boursin", "1", "-1", "0", "0", "/workspace/user/project"),
		devinSessionLine("2", "persistent-boursin", "1", "0", "-1", "0", "/workspace/user/project"),
		devinSessionLine("2", "persistent-boursin", "1", "0", "0", "-1", "/workspace/user/project"),
		"::end",
	}
	out := fullOutput(lines...)

	raw, err := parseCollectOutput(out, collectPlan.full)
	require.NoError(t, err)
	assert.Empty(t, devinOf(raw).Locks)
	assert.Empty(t, devinOf(raw).Sessions)
}

// The live section reads session_locks and joins each valid lock's session
// row; the stopped section lists the visible sessions of the last seven days.
// sqlite3 is only invoked with -readonly and the validated session ID is the
// only varying text in its query.
func TestDevinCollectSections(t *testing.T) {
	sections := devinCollect{}.Sections()
	require.Len(t, sections, 2)

	locks := sections[0]
	assert.Equal(t, "locks", locks.Name)
	assert.Equal(t, ports.StageLive, locks.Stage)
	assert.False(t, locks.Files)
	assert.Contains(t, locks.Script, `.local/share/devin/cli/session_locks`)
	assert.Contains(t, locks.Script, `sessions.db`)
	assert.Contains(t, locks.Script,
		`SELECT coalesce(s.created_at, 0) || char(9) || coalesce(s.last_activity_at, 0) || char(9)`)
	assert.Contains(t, locks.Script, `(SELECT max(m.created_at) FROM message_nodes m WHERE m.session_id = s.id)`)
	assert.Contains(t, locks.Script, `(SELECT max(m.row_id) FROM message_nodes m WHERE m.session_id = s.id)`)
	assert.Contains(t, locks.Script, `coalesce(s.main_chain_id, 0)`)
	assert.Contains(t, locks.Script, `FROM sessions s WHERE s.id = '$sid' AND s.hidden = 0 LIMIT 1`)
	assert.Contains(t, locks.Script, `sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null | head -n 1`)

	sessions := sections[1]
	assert.Equal(t, "sessions", sessions.Name)
	assert.Equal(t, ports.StageStopped, sessions.Stage)
	assert.False(t, sessions.Files)
	assert.Contains(t, sessions.Script, `(SELECT max(m.created_at) FROM message_nodes m WHERE m.session_id = s.id)`)
	assert.Contains(t, sessions.Script, `(SELECT max(m.row_id) FROM message_nodes m WHERE m.session_id = s.id)`)
	assert.Contains(t, sessions.Script, `coalesce(s.main_chain_id, 0)`)
	assert.Contains(t, sessions.Script, `s.hidden = 0 AND s.last_activity_at >= (strftime('%s', 'now') - 604800)`)
	assert.Contains(t, sessions.Script, `ORDER BY s.last_activity_at DESC LIMIT 100`)
	assert.Contains(t, sessions.Script, `sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null`)

	assert.Equal(t, []string{"devin"}, devinCollect{}.ProcessHints())
	assert.Equal(t,
		"Devin CLI reports no detailed turn state; the dashboard only knows it is running.",
		devinCollect{}.StateNote(ports.StateNoteInput{State: StateRun}))
	assert.Empty(t, devinCollect{}.StateNote(ports.StateNoteInput{State: StateStop}))
}

func writeDevinCollectLock(t *testing.T, home, sessionID, content string) {
	t.Helper()
	dir := filepath.Join(home, ".local", "share", "devin", "cli", "session_locks")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, sessionID+".lock"), []byte(content), 0o600))
}

func createDevinCollectDB(t *testing.T, home string, now int64) {
	t.Helper()
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 is not on PATH")
	}
	dir := filepath.Join(home, ".local", "share", "devin", "cli")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	db := filepath.Join(dir, "sessions.db")

	var sql strings.Builder
	sql.WriteString("CREATE TABLE sessions (" +
		"id TEXT PRIMARY KEY, working_directory TEXT, created_at INTEGER, last_activity_at INTEGER, " +
		"hidden INTEGER NOT NULL DEFAULT 0, main_chain_id INTEGER);")
	sql.WriteString("CREATE TABLE message_nodes (" +
		"row_id INTEGER PRIMARY KEY, session_id TEXT, node_id INTEGER, parent_node_id INTEGER, " +
		"chat_message TEXT, created_at INTEGER, metadata TEXT);")
	fmt.Fprintf(&sql, "INSERT INTO sessions VALUES ('persistent-boursin', "+
		"'/workspace/user/project' || char(9) || 'tabbed' || char(10) || 'evil', %d, %d, 0, 12);",
		now-3600, now-30)
	fmt.Fprintf(&sql, "INSERT INTO sessions VALUES ('finished-cheddar', '/workspace/user/stopped', %d, %d, 0, 8);",
		now-7200, now-60)
	fmt.Fprintf(&sql,
		"INSERT INTO sessions VALUES ('hidden-session', '/workspace/user/hidden', %d, %d, 1, NULL);",
		now-10, now-10)
	fmt.Fprintf(&sql, "INSERT INTO sessions VALUES ('stale-session', '/workspace/user/stale', %d, %d, 0, NULL);",
		now-800000, now-700000)
	fmt.Fprintf(&sql,
		"INSERT INTO message_nodes(row_id, session_id, node_id, parent_node_id, chat_message, created_at, metadata) VALUES "+
			"(10, 'persistent-boursin', 10, 0, '{}', %d, '{}'),"+
			"(12, 'persistent-boursin', 12, 10, '{}', %d, '{}'),"+
			"(8, 'finished-cheddar', 8, 0, '{}', %d, '{}');",
		now-45, now-20, now-50)
	out, err := exec.Command(sqlite, db, sql.String()).CombinedOutput() //nolint:gosec // this test's own database
	require.NoError(t, err, string(out))
}

// The scripts run for real against a fake home: valid locks are printed even
// when their session has no database row, invalid lock names and malformed
// lock PIDs are skipped, newline characters in a working directory cannot
// break the row protocol while its tabs remain part of the final field, and
// hidden or stale sessions are not listed.
func TestRunLocal_DevinSectionsReadLocksAndTheSessionsDatabase(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	now := time.Now().Unix()
	createDevinCollectDB(t, home, now)
	writeDevinCollectLock(t, home, "persistent-boursin", "230")
	writeDevinCollectLock(t, home, "no-row-session", "240\n")
	writeDevinCollectLock(t, home, "malformed-session", "not-a-pid\n")
	writeDevinCollectLock(t, home, "extra-lines", "240\nextra\n")
	writeDevinCollectLock(t, home, "-leading", "220\n")
	writeDevinCollectLock(t, home, "bad;id", "220\n")

	out, err := runLocal(context.Background(), devinLocksScript)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		devinLockLine("230", "persistent-boursin", devinUnix(now-3600), devinUnix(now-30),
			devinUnix(now-20), "12", "12", "/workspace/user/project\ttabbedevil"),
		devinLockLine("240", "no-row-session", "", "", "", "", "", ""),
	}, nonEmptyLines(string(out)))

	out, err = runLocal(context.Background(), devinSessionsScript)
	require.NoError(t, err)
	assert.Equal(t, []string{
		devinSessionLine(devinUnix(now-30), "persistent-boursin", devinUnix(now-3600),
			devinUnix(now-20), "12", "12", "/workspace/user/project\ttabbedevil"),
		devinSessionLine(devinUnix(now-60), "finished-cheddar", devinUnix(now-7200),
			devinUnix(now-50), "8", "8", "/workspace/user/stopped"),
	}, nonEmptyLines(string(out)))
}

func TestRunLocal_DevinSectionsPrintNothingUsefulWithoutTheDatabase(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	writeDevinCollectLock(t, home, "persistent-boursin", "230\n")

	out, err := runLocal(context.Background(), devinLocksScript)
	require.NoError(t, err)
	assert.Equal(t, []string{
		devinLockLine("230", "persistent-boursin", "", "", "", "", "", ""),
	}, nonEmptyLines(string(out)))

	out, err = runLocal(context.Background(), devinSessionsScript)
	require.NoError(t, err)
	assert.Empty(t, nonEmptyLines(string(out)))
}

func nonEmptyLines(out string) []string {
	var lines []string
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// A lock whose PID is the interactive devin process itself, or one of its
// descendants (`devin acp` holds the lock on devin 3000.17.20), names the
// process's session. Devin records no turn state, so a live session is run,
// never busy, waiting or idle.
func TestBuildTasks_DevinMatchesALockInTheProcessTree(t *testing.T) {
	for _, tt := range []struct {
		name    string
		lockPID int
	}{
		{name: "the interactive process's own PID", lockPID: 220},
		{name: "the devin acp child's PID", lockPID: 230},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := devinFixture()
			f.DevinLocks = []devinLock{
				devinLockRow(tt.lockPID, devinSessionA, hostNow-3600, hostNow-30, "/workspace/user/project"),
			}
			f.DevinSessions = []devinSession{
				devinSessionRow(devinSessionA, hostNow-3600, hostNow-30, "/workspace/user/project"),
			}

			tasks := buildTasks("", f.snapshot(), collectedAt)
			require.Len(t, tasks, 1)
			task := tasks[0]
			assert.Equal(t, "local:devin:"+devinSessionA, task.ID)
			assert.Equal(t, AgentDevin, task.Agent)
			assert.Equal(t, devinSessionA, task.SessionID)
			assert.Equal(t, "/workspace/user/project", task.CWD, "the database's working directory wins over the process's")
			assert.Equal(t, 220, task.PID)
			assert.Equal(t, StateRun, task.State)
			assert.Equal(t, hostAgo(30), task.StatusSince)
			assert.Equal(t, hostAgo(3600), task.StartedAt)
			assert.Equal(t, Location{Kind: LocationTmux, TmuxSession: "task-c810dc23", Attachable: true}, task.Location)
			require.NotNil(t, task.Log)
			assert.Equal(t, hostNow-30, task.Log.ModTime)

			workdir := task.WorkdirSession()
			assert.Equal(t, agent.Devin, workdir.Key.Agent)
			assert.Equal(t, devinSessionA, workdir.Key.SessionID)
			assert.Equal(t, 220, workdir.PID)
			assert.Equal(t, task.CWD, workdir.CWD)

			assert.Equal(t, []Task{task}, buildLiveTasks("", f.snapshot(), collectedAt),
				"the full and attention collections decide the same live Devin task")
		})
	}
}

// Without a database row the process's own cwd is the fallback. With no
// last_activity_at, created_at is when the session was last known to change,
// but it is not transcript progress and does not form a summary fingerprint.
func TestBuildTasks_DevinUsesTheProcessCWDAndCreatedAtAsFallbacks(t *testing.T) {
	f := devinFixture()
	f.DevinLocks = []devinLock{devinLockRow(230, devinSessionA, hostNow-3600, 0, "")}

	task := buildTasks("", f.snapshot(), collectedAt)[0]
	assert.Equal(t, "/workspace/user/process-cwd", task.CWD)
	assert.Equal(t, hostAgo(3600), task.StartedAt)
	assert.Equal(t, hostAgo(3600), task.StatusSince)
	assert.Nil(t, task.Log, "created_at alone does not version the transcript")

	f.DevinLocks = []devinLock{devinLockRow(230, devinSessionA, 0, 0, "")}
	task = buildTasks("", f.snapshot(), collectedAt)[0]
	assert.Nil(t, task.StartedAt)
	assert.Nil(t, task.StatusSince)
	assert.Nil(t, task.Log)
}

func TestBuildTasks_DevinLiveLogVersionTracksTranscriptProgress(t *testing.T) {
	f := devinFixture()
	lock := devinLockRow(230, devinSessionA, hostNow-3600, hostNow-100, "/workspace/user/project")
	lock.MaxMessageCreatedAt = hostNow - 40
	lock.MaxMessageRowID = 12
	lock.MainChainID = 12
	f.DevinLocks = []devinLock{lock}

	tasks := buildTasks("", f.snapshot(), collectedAt)
	require.Len(t, tasks, 1)
	require.NotNil(t, tasks[0].Log)
	base := *tasks[0].Log
	assert.Equal(t, LogVersion{ModTime: hostNow - 40, Size: 12, File: "chain:12"}, base)
	live := buildLiveTasks("", f.snapshot(), collectedAt)
	require.Len(t, live, 1)
	require.NotNil(t, live[0].Log)
	assert.Equal(t, base, *live[0].Log,
		"the live lock alone carries the same fingerprint in the attention collection")

	lock.MaxMessageCreatedAt = hostNow - 20
	lock.MaxMessageRowID = 13
	f.DevinLocks = []devinLock{lock}
	changed := *buildTasks("", f.snapshot(), collectedAt)[0].Log
	assert.NotEqual(t, base, changed,
		"a new message_nodes row changes the fingerprint even when last_activity_at does not move")
	assert.Equal(t, LogVersion{ModTime: hostNow - 20, Size: 13, File: "chain:12"}, changed)
}

// The stopped sessions section never replaces a live lock's fingerprint:
// the attention collection has only the lock, and both collection shapes must
// decide the same live task.
func TestBuildTasks_DevinLiveLockFingerprintWinsOverTheSessionsRow(t *testing.T) {
	f := devinFixture()
	lock := devinLockRow(230, devinSessionA, hostNow-3600, hostNow-30, "/workspace/user/project")
	lock.MaxMessageCreatedAt = hostNow - 20
	lock.MaxMessageRowID = 20
	lock.MainChainID = 20
	f.DevinLocks = []devinLock{lock}
	session := devinSessionRow(devinSessionA, hostNow-3600, hostNow-100, "/workspace/user/project")
	session.MaxMessageCreatedAt = hostNow - 10
	session.MaxMessageRowID = 10
	session.MainChainID = 10
	f.DevinSessions = []devinSession{session}

	tasks := buildTasks("", f.snapshot(), collectedAt)
	require.Len(t, tasks, 1)
	require.NotNil(t, tasks[0].Log)
	assert.Equal(t, LogVersion{ModTime: hostNow - 20, Size: 20, File: "chain:20"}, *tasks[0].Log)
}

func TestBuildTasks_DevinStoppedLogVersionTracksTranscriptProgress(t *testing.T) {
	f := devinFixture()
	f.Processes = f.Processes[:1]
	f.ProcessCWDs = nil
	session := devinSessionRow(devinSessionA, hostNow-3600, hostNow-100, "/workspace/user/project")
	session.MaxMessageCreatedAt = hostNow - 40
	session.MaxMessageRowID = 12
	session.MainChainID = 12
	f.DevinSessions = []devinSession{session}

	tasks := buildTasks("", f.snapshot(), collectedAt)
	require.Len(t, tasks, 1)
	require.NotNil(t, tasks[0].Log)
	base := *tasks[0].Log
	assert.Equal(t, LogVersion{ModTime: hostNow - 40, Size: 12, File: "chain:12"}, base)

	session.MaxMessageCreatedAt = hostNow - 20
	session.MaxMessageRowID = 13
	f.DevinSessions = []devinSession{session}
	changed := *buildTasks("", f.snapshot(), collectedAt)[0].Log
	assert.NotEqual(t, base, changed,
		"a new message_nodes row changes the fingerprint even when last_activity_at does not move")
	assert.Equal(t, LogVersion{ModTime: hostNow - 20, Size: 13, File: "chain:12"}, changed)
}

func TestDevinLogVersionChangesWhenMainChainChanges(t *testing.T) {
	base := devinLogVersion(hostNow-100, hostNow-40, 12, 12)
	reverted := devinLogVersion(hostNow-100, hostNow-40, 12, 2)
	require.NotNil(t, base)
	require.NotNil(t, reverted)
	assert.Equal(t, base.ModTime, reverted.ModTime)
	assert.Equal(t, base.Size, reverted.Size)
	assert.Equal(t, "chain:12", base.File)
	assert.Equal(t, "chain:2", reverted.File)
	assert.NotEqual(t, *base, *reverted,
		"moving main_chain_id changes the fingerprint even when activity and max row_id do not")
}

func TestDevinLogVersionRequiresAtLeastOneSignal(t *testing.T) {
	assert.Nil(t, devinLogVersion(0, 0, 0, 0))
	for name, version := range map[string]*LogVersion{
		"last activity":  devinLogVersion(hostNow-100, 0, 0, 0),
		"message time":   devinLogVersion(0, hostNow-40, 0, 0),
		"message row id": devinLogVersion(0, 0, 12, 0),
		"main chain":     devinLogVersion(0, 0, 0, 12),
	} {
		assert.NotNil(t, version, name)
	}
}

// A lock of another process does not explain this one: the interactive
// devin is still listed live, by pid and without a session ID, so a Devin
// release that changes its lock layout never makes a running agent look
// stopped.
func TestBuildTasks_DevinProcessWithoutAMatchingLockIsUnexplained(t *testing.T) {
	for name, locks := range map[string][]devinLock{
		"no lock at all": nil,
		"a lock of another pid": {
			devinLockRow(999, devinSessionA, hostNow-3600, hostNow-30, "/workspace/user/project"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := devinFixture()
			f.DevinLocks = locks

			tasks := buildTasks("", f.snapshot(), collectedAt)
			require.Len(t, tasks, 1)
			task := tasks[0]
			assert.Equal(t, "local:devin:pid-220", task.ID)
			assert.Equal(t, AgentDevin, task.Agent)
			assert.Empty(t, task.SessionID)
			assert.Equal(t, "/workspace/user/process-cwd", task.CWD)
			assert.Equal(t, 220, task.PID)
			assert.Equal(t, StateRun, task.State)
			assert.Nil(t, task.StartedAt)
			assert.Nil(t, task.StatusSince)
			assert.Nil(t, task.Log)
		})
	}
}

// Two locks can name one session (Devin may write the parent's PID in one
// and the `devin acp` child's in another). The task is listed once, with the
// newest activity of the locks that name it, even when two interactive
// devin processes appear to hold it.
func TestBuildTasks_DevinDuplicateSessionLocksAreListedOnce(t *testing.T) {
	t.Run("in one process tree", func(t *testing.T) {
		f := devinFixture()
		f.DevinLocks = []devinLock{
			devinLockRow(220, devinSessionA, hostNow-3600, hostNow-300, "/workspace/user/project"),
			devinLockRow(230, devinSessionA, hostNow-3600, hostNow-30, "/workspace/user/project"),
		}

		tasks := buildTasks("", f.snapshot(), collectedAt)
		require.Len(t, tasks, 1)
		assert.Equal(t, devinSessionA, tasks[0].SessionID)
		assert.Equal(t, hostAgo(30), tasks[0].StatusSince)
	})

	t.Run("across two process trees", func(t *testing.T) {
		f := devinFixture()
		f.Processes = append(f.Processes,
			devinProcess(240, 30, "devin"), devinProcess(241, 240, "devin acp"))
		f.DevinLocks = []devinLock{
			devinLockRow(230, devinSessionA, hostNow-3600, hostNow-300, "/workspace/user/project"),
			devinLockRow(241, devinSessionA, hostNow-3600, hostNow-30, "/workspace/user/project"),
		}

		tasks := buildTasks("", f.snapshot(), collectedAt)
		require.Len(t, tasks, 1)
		assert.Equal(t, devinSessionA, tasks[0].SessionID)
		assert.Equal(t, 240, tasks[0].PID, "the newest lock's process tree is the one listed")
		assert.Equal(t, hostAgo(30), tasks[0].StatusSince)
	})
}

// The sessions table is the stopped list: newest activity first, each
// session once, and the row's activity and message progress are the version
// of its conversation record.
func TestBuildTasks_DevinStoppedSessions(t *testing.T) {
	f := devinFixture()
	f.Processes = f.Processes[:1]
	f.ProcessCWDs = nil
	f.DevinSessions = []devinSession{
		devinSessionRow(devinSessionA, hostNow-7200, hostNow-60, "/workspace/user/older-first-in-input"),
		devinSessionRow(devinSessionB, hostNow-3600, hostNow-20, "/workspace/user/newest"),
		devinSessionRow(devinSessionA, hostNow-7200, hostNow-10, "/workspace/user/newer-duplicate"),
	}

	tasks := buildTasks("", f.snapshot(), collectedAt)
	require.Len(t, tasks, 2)
	assert.Equal(t, "local:devin:"+devinSessionA, tasks[0].ID)
	assert.Equal(t, hostAgo(10), tasks[0].StatusSince)
	assert.Equal(t, "/workspace/user/newer-duplicate", tasks[0].CWD)
	require.NotNil(t, tasks[0].Log)
	assert.Equal(t, hostNow-10, tasks[0].Log.ModTime)
	assert.Zero(t, tasks[0].Log.Size, "a row without message_nodes has no transcript progress")
	assert.Equal(t, "local:devin:"+devinSessionB, tasks[1].ID)
	assert.Equal(t, hostAgo(20), tasks[1].StatusSince)
	assert.Equal(t, StateStop, tasks[0].State)
	assert.Equal(t, Location{Kind: LocationNone}, tasks[0].Location)
}

// A session with a live task is not listed as stopped too. As with Claude, a
// pid-only live task is most likely writing the newest row in its directory;
// that row is its own, while older rows of the directory remain resumable.
// Equal activity is not enough to choose between two locks: the smaller PID
// is the deterministic parent-first choice.
func TestDevinLockNewerBreaksAnActivityTieByPID(t *testing.T) {
	parent := devinLock{PID: 220, SessionID: devinSessionA, LastActivityAt: hostNow - 30}
	child := devinLock{PID: 230, SessionID: devinSessionA, LastActivityAt: hostNow - 30}

	assert.True(t, devinLockNewer(parent, child))
	assert.False(t, devinLockNewer(child, parent))
}

// A malformed process table can name one PID twice and close a cycle below
// the interactive process. Descendant collection ends at the PIDs it has
// already seen instead of walking that cycle forever.
func TestDevinDescendantPIDsEndsAMalformedCycle(t *testing.T) {
	processes := []process{
		devinProcess(220, 30, "devin"),
		devinProcess(230, 220, "devin acp"),
		devinProcess(240, 230, "sh"),
		devinProcess(230, 240, "devin acp"),
	}

	assert.Equal(t, map[int]bool{220: true, 230: true, 240: true}, devinDescendantPIDs(processes, 220))
}

func TestBuildTasks_DevinStoppedSessionsSkipLiveAndClaimedRows(t *testing.T) {
	t.Run("a session with a live task", func(t *testing.T) {
		f := devinFixture()
		f.DevinLocks = []devinLock{
			devinLockRow(230, devinSessionA, hostNow-3600, hostNow-30, "/workspace/user/project"),
		}
		f.DevinSessions = []devinSession{
			devinSessionRow(devinSessionA, hostNow-3600, hostNow-30, "/workspace/user/project"),
			devinSessionRow(devinSessionB, hostNow-7200, hostNow-60, "/workspace/user/stopped"),
		}

		tasks := buildTasks("", f.snapshot(), collectedAt)
		require.Len(t, tasks, 2)
		assert.Equal(t, devinSessionA, tasks[0].SessionID)
		assert.Equal(t, StateRun, tasks[0].State)
		assert.Equal(t, devinSessionB, tasks[1].SessionID)
		assert.Equal(t, StateStop, tasks[1].State)
	})

	t.Run("the newest row of an unexplained process's directory", func(t *testing.T) {
		f := devinFixture()
		f.DevinSessions = []devinSession{
			devinSessionRow("claimed-newest", hostNow-4000, hostNow-20, "/workspace/user/process-cwd"),
			devinSessionRow("other-directory", hostNow-5000, hostNow-40, "/workspace/user/other"),
			devinSessionRow("claimed-older", hostNow-7200, hostNow-60, "/workspace/user/process-cwd"),
		}

		tasks := buildTasks("", f.snapshot(), collectedAt)
		require.Len(t, tasks, 3)
		assert.Equal(t, "local:devin:pid-220", tasks[0].ID)
		assert.Equal(t, "other-directory", tasks[1].SessionID)
		assert.Equal(t, "claimed-older", tasks[2].SessionID)
	})
}

// `connect` and `worker` are hidden non-interactive subcommands, not sessions.
// They must neither become pid-only tasks nor claim the newest stopped row of
// their working directory.
func TestBuildTasks_DevinConnectAndWorkerAreNotTasks(t *testing.T) {
	for _, command := range []string{"devin connect ABC123", "devin worker start"} {
		t.Run(command, func(t *testing.T) {
			f := devinFixture()
			f.Processes[1].Command = command
			f.DevinSessions = []devinSession{
				devinSessionRow(devinSessionA, hostNow-3600, hostNow-30, "/workspace/user/process-cwd"),
			}

			tasks := buildTasks("", f.snapshot(), collectedAt)
			require.Len(t, tasks, 1)
			assert.Equal(t, "local:devin:"+devinSessionA, tasks[0].ID)
			assert.Equal(t, StateStop, tasks[0].State)
			assert.NotEqual(t, "local:devin:pid-220", tasks[0].ID)
		})
	}
}
