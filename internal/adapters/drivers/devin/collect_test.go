package devin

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

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/homedir"
	"panemux/internal/ports"
)

const (
	devinSessionA = "persistent-boursin"
	devinSessionB = "finished-cheddar"
	hostNow       = 1790346631
)

func devinProcess(pid, ppid int, command string) ports.Process {
	return ports.Process{PID: pid, PPID: ppid, Command: command}
}

func devinLockRow(pid int, sessionID string, createdAt, lastActivityAt int64, cwd string) Lock {
	return Lock{PID: pid, SessionID: sessionID, CreatedAt: createdAt, LastActivityAt: lastActivityAt, CWD: cwd}
}

func devinSessionRow(sessionID string, createdAt, lastActivityAt int64, cwd string) Session {
	return Session{SessionID: sessionID, CreatedAt: createdAt, LastActivityAt: lastActivityAt, CWD: cwd}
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
func TestCollected_ReadsTheDevinSections(t *testing.T) {
	collected := &Collected{}
	collected.AddRow("locks", devinLockLine(
		"220", "persistent-boursin", "1790340000", "1790346600", "1790346650", "42", "42",
		"/workspace/user/project\tnested",
	))
	collected.AddRow("locks", devinLockLine("230", "plain-id", "", "", "", "", "", ""))
	collected.AddRow("sessions", devinSessionLine(
		"1790346600", "persistent-boursin", "1790340000", "1790346650", "42", "42",
		"/workspace/user/project\tnested",
	))
	collected.AddRow("sessions", devinSessionLine("1790340000", "finished-cheddar", "1790330000", "0", "0", "0", ""))

	assert.Equal(t, []Lock{
		{PID: 220, SessionID: "persistent-boursin", CreatedAt: 1790340000, LastActivityAt: 1790346600,
			MaxMessageCreatedAt: 1790346650, MaxMessageRowID: 42, MainChainID: 42, CWD: "/workspace/user/project\tnested"},
		{PID: 230, SessionID: "plain-id"},
	}, collected.Locks)
	assert.Equal(t, []Session{
		{SessionID: "persistent-boursin", CreatedAt: 1790340000, LastActivityAt: 1790346600,
			MaxMessageCreatedAt: 1790346650, MaxMessageRowID: 42, MainChainID: 42, CWD: "/workspace/user/project\tnested"},
		{SessionID: "finished-cheddar", CreatedAt: 1790330000, LastActivityAt: 1790340000},
	}, collected.Sessions)
}

// Rows that are not in the sections' shape, whose PID or timestamps are not
// integers, or whose session ID is outside Devin CLI's slug shape are not
// interpreted. A session ID is validated before it can become part of a task
// ID or a resume argument.
func TestCollected_SkipsMalformedDevinRows(t *testing.T) {
	longID := strings.Repeat("a", 129)
	collected := &Collected{}
	for _, line := range []string{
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
	} {
		collected.AddRow("locks", line)
	}
	for _, line := range []string{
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
	} {
		collected.AddRow("sessions", line)
	}

	assert.Empty(t, collected.Locks)
	assert.Empty(t, collected.Sessions)
}

// The live section reads session_locks and joins each valid lock's session
// row; the stopped section lists the visible sessions of the last seven days.
// sqlite3 is only invoked with -readonly and the validated session ID is the
// only varying text in its query.
func TestDevinCollectSections(t *testing.T) {
	sections := Driver{}.Sections()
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

	assert.Equal(t, []string{"devin"}, Driver{}.ProcessHints())
	assert.Equal(t,
		"Devin CLI reports no detailed turn state; the dashboard only knows it is running.",
		Driver{}.StateNote(ports.StateNoteInput{State: domainagent.StateRun}))
	assert.Empty(t, Driver{}.StateNote(ports.StateNoteInput{State: domainagent.StateStop}))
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

func TestDevinLockNewerBreaksAnActivityTieByPID(t *testing.T) {
	parent := Lock{PID: 220, SessionID: devinSessionA, LastActivityAt: hostNow - 30}
	child := Lock{PID: 230, SessionID: devinSessionA, LastActivityAt: hostNow - 30}

	assert.True(t, devinLockNewer(parent, child))
	assert.False(t, devinLockNewer(child, parent))
}

// A malformed process table can name one PID twice and close a cycle below
// the interactive process. Descendant collection ends at the PIDs it has
// already seen instead of walking that cycle forever.
func TestDevinDescendantPIDsEndsAMalformedCycle(t *testing.T) {
	processes := []ports.Process{
		devinProcess(220, 30, "devin"),
		devinProcess(230, 220, "devin acp"),
		devinProcess(240, 230, "sh"),
		devinProcess(230, 240, "devin acp"),
	}

	assert.Equal(t, map[int]bool{220: true, 230: true, 240: true}, devinDescendantPIDs(processes, 220))
}
