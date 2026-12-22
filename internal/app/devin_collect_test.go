package app

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	domainagent "panemux/internal/domain/agent"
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
			assert.Equal(t, domainagent.StateRun, task.State)
			assert.Equal(t, hostAgo(30), task.StatusSince)
			assert.Equal(t, hostAgo(3600), task.StartedAt)
			assert.Equal(t, Location{Kind: LocationTmux, TmuxSession: "task-c810dc23", Attachable: true}, task.Location)
			require.NotNil(t, task.Log)
			assert.Equal(t, hostNow-30, task.Log.ModTime)

			workdir := workdirSession(task)
			assert.Equal(t, string(agent.Devin), workdir.Agent)
			assert.Equal(t, devinSessionA, workdir.SessionID)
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
			assert.Equal(t, domainagent.StateRun, task.State)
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
	assert.Equal(t, domainagent.StateStop, tasks[0].State)
	assert.Equal(t, Location{Kind: LocationNone}, tasks[0].Location)
}

// A session with a live task is not listed as stopped too. As with Claude, a
// pid-only live task is most likely writing the newest row in its directory;
// that row is its own, while older rows of the directory remain resumable.
// Equal activity is not enough to choose between two locks: the smaller PID
// is the deterministic parent-first choice.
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
		assert.Equal(t, domainagent.StateRun, tasks[0].State)
		assert.Equal(t, devinSessionB, tasks[1].SessionID)
		assert.Equal(t, domainagent.StateStop, tasks[1].State)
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
			assert.Equal(t, domainagent.StateStop, tasks[0].State)
			assert.NotEqual(t, "local:devin:pid-220", tasks[0].ID)
		})
	}
}
