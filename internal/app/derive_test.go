package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	claudedriver "panemux/internal/adapters/drivers/claude"
	codexdriver "panemux/internal/adapters/drivers/codex"
	"panemux/internal/agent"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
	"panemux/internal/session"
)

// collectedAt is panemux's own clock at collection time; hostNow is the
// host's. They differ on purpose, so every test also shows that times are
// carried over by age rather than copied across two clocks.
var collectedAt = time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)

const hostNow int64 = 1_790_000_000

func stateJSON(pid int, sessionID, status string) []byte {
	return []byte(fmt.Sprintf(
		`{"pid":%d,"sessionId":%q,"cwd":"/workspace/user/project","status":%q,`+
			`"waitingFor":"input needed","statusUpdatedAt":%d,"startedAt":%d,"procStart":"512","kind":"interactive"}`,
		pid, sessionID, status, (hostNow-180)*1000, (hostNow-3600)*1000))
}

func claudeProc(pid, ppid int) process {
	return process{PID: pid, PPID: ppid, Command: "/usr/local/bin/claude --verbose"}
}

func findTask(t *testing.T, tasks []Task, id string) Task {
	t.Helper()
	for _, task := range tasks {
		if task.ID == id {
			return task
		}
	}
	require.Failf(t, "task not found", "id %q in %+v", id, tasks)
	return Task{}
}

type captureStoppedCollection struct {
	live []ports.Session
	got  []ports.Session
}

func (c *captureStoppedCollection) AddRow(string, string)          {}
func (c *captureStoppedCollection) AddFile(string, string, []byte) {}
func (c *captureStoppedCollection) Prepared() ports.AgentCollection {
	return c
}
func (c *captureStoppedCollection) LiveSessions(ports.HostObservation) []ports.Session {
	return c.live
}
func (c *captureStoppedCollection) StoppedSessions(
	_ ports.HostObservation, live []ports.Session,
) []ports.StoppedSession {
	c.got = append([]ports.Session(nil), live...)
	return nil
}
func (c *captureStoppedCollection) LogVersionFor(_ string, current *ports.LogVersion) *ports.LogVersion {
	return current
}

// The live sessions handed back for stopped-session narrowing are exactly
// the values the driver returned, not a reconstruction of their identity
// fields. The core may copy evidence before stamping its observation time;
// it may not edit the driver's own value.
func TestBuildTasks_StoppedSessionsReceiveTheLiveSessionsTheirDriverReturned(t *testing.T) {
	session := ports.Session{
		SessionID: "persistent-boursin",
		CWD:       "/workspace/user/project",
		Location:  ports.Location{Kind: ports.LocationOutside, PaneID: "pane-1"},
		Log:       &ports.LogVersion{File: "session-log", ModTime: hostNow - 10, Size: 42},
		Evidence: []domainagent.Evidence{
			{Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning},
			{Source: domainagent.SourceStateFile, Reading: domainagent.ReadingNoSession, Since: (hostNow - 20) * 1000},
		},
		StartedAt: (hostNow - 30) * 1000,
		PID:       220,
	}
	collected := &captureStoppedCollection{live: []ports.Session{session}}
	raw := fixtureRaw{Now: hostNow}.snapshot()
	raw.Agents[agent.Devin] = collected

	_ = buildTasks("", raw, collectedAt)

	require.Len(t, collected.got, 1)
	assert.Equal(t, session, collected.got[0])
}

func TestBuildTasks_LiveClaudeStatusMapsToState(t *testing.T) {
	cases := []struct {
		status string
		want   State
	}{
		{"busy", domainagent.StateBusy},
		{"waiting", domainagent.StateWait},
		{"idle", domainagent.StateIdle},
		{"", domainagent.StateUnknown},
		{"something-new", domainagent.StateUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			raw := fixtureRaw{
				Now:        hostNow,
				StateFiles: []stateFile{{Name: "121.json", Data: stateJSON(121, "sess-a", tc.status)}},
				Processes:  []process{claudeProc(121, 1)},
			}.snapshot()
			tasks := buildTasks("", raw, collectedAt)
			require.Len(t, tasks, 1)
			task := tasks[0]
			assert.Equal(t, tc.want, task.State)
			assert.Equal(t, "local:claude:sess-a", task.ID)
			assert.Equal(t, AgentClaude, task.Agent)
			assert.Equal(t, "sess-a", task.SessionID)
			assert.Equal(t, "/workspace/user/project", task.CWD)
			assert.Equal(t, 121, task.PID)
			require.NotNil(t, task.StatusSince)
			assert.Equal(t, collectedAt.Add(-180*time.Second), *task.StatusSince)
			require.NotNil(t, task.StartedAt)
			assert.Equal(t, collectedAt.Add(-time.Hour), *task.StartedAt)
		})
	}
}

func TestBuildTasks_WaitingForIsOnlyReportedWhileWaiting(t *testing.T) {
	raw := fixtureRaw{
		Now: hostNow,
		StateFiles: []stateFile{
			{Name: "1.json", Data: stateJSON(1, "waiting", "waiting")},
			{Name: "2.json", Data: stateJSON(2, "busy", "busy")},
		},
		Processes: []process{claudeProc(1, 0), claudeProc(2, 0)},
	}.snapshot()
	tasks := buildTasks("", raw, collectedAt)
	assert.Equal(t, "input needed", findTask(t, tasks, "local:claude:waiting").WaitingFor)
	assert.Empty(t, findTask(t, tasks, "local:claude:busy").WaitingFor)
}

// A state file only describes a running agent while its pid belongs to a
// claude process. A leftover file whose pid is gone, or was reused by an
// unrelated process (after a reboot, pids start over), must not be listed as
// running.
func TestBuildTasks_StateFileNeedsALiveClaudeProcess(t *testing.T) {
	cases := map[string]struct {
		procs []process
		live  bool
	}{
		"pid alive and claude": {[]process{claudeProc(121, 1)}, true},
		"claude found by any argv path": {
			[]process{{PID: 121, Command: "node /usr/lib/node_modules/@anthropic-ai/claude-code/cli.js"}}, true,
		},
		"claude binary under versions": {
			[]process{{PID: 121, Command: "/workspace/user/.local/share/claude/versions/2.1.282"}}, true,
		},
		"pid gone":                        {[]process{{PID: 999, PPID: 1, Command: "bash"}}, false},
		"pid reused by unrelated process": {[]process{{PID: 121, Command: "/usr/sbin/sshd -D"}}, false},
		"pid reused by a process reading a file under ~/.claude": {
			[]process{{PID: 121, Command: "less /workspace/user/.claude/projects/x/sess-a.jsonl"}}, false,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			raw := fixtureRaw{
				Now:        hostNow,
				StateFiles: []stateFile{{Name: "121.json", Data: stateJSON(121, "sess-a", "busy")}},
				Processes:  tc.procs,
			}.snapshot()
			tasks := buildTasks("", raw, collectedAt)
			if tc.live {
				require.Len(t, tasks, 1)
				assert.Equal(t, domainagent.StateBusy, tasks[0].State)
			} else {
				assert.Empty(t, tasks)
			}
		})
	}
}

// A state file the dashboard cannot read is not a task of its own (issue
// #313). The live claude process the pid in its name points to is shown as
// any claude process no state file describes would be: unknown, by its pid,
// located like any running task. A pid in the unreadable content does not
// count as describing a process either.
func TestBuildTasks_UnreadableStateFileLeavesItsProcessAsAPidTask(t *testing.T) {
	cases := map[string][]byte{
		"not json":              []byte("{"),
		"not an object":         []byte("[5]"),
		"no session id":         []byte(`{"pid":5}`),
		"invalid session id":    []byte(`{"pid":5,"sessionId":"../x"}`),
		"session id not string": []byte(`{"pid":5,"sessionId":7}`),
		"no pid":                []byte(`{"sessionId":"abc"}`),
		"pid not a number":      []byte(`{"pid":"5","sessionId":"abc"}`),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			raw := fixtureRaw{
				Now:         hostNow,
				StateFiles:  []stateFile{{Name: "5.json", Data: data}},
				Processes:   []process{claudeProc(5, 4), {PID: 4, PPID: 1, Command: "bash"}},
				TmuxPanes:   []tmuxPane{{PanePID: 4, Session: "work"}},
				ProcessCWDs: map[int]string{5: "/workspace/user/project"},
			}.snapshot()
			tasks := buildTasks("build-box", raw, collectedAt)
			require.Len(t, tasks, 1)
			task := tasks[0]
			assert.Equal(t, domainagent.StateUnknown, task.State)
			assert.Equal(t, "ssh:build-box:claude:pid-5", task.ID)
			assert.Equal(t, "build-box", task.Host)
			assert.Empty(t, task.SessionID)
			assert.Equal(t, 5, task.PID)
			assert.Equal(t, "/workspace/user/project", task.CWD)
			assert.Equal(t, Location{Kind: LocationTmux, TmuxSession: "work", Attachable: true}, task.Location)
		})
	}
}

// Every field is optional (issue #252), so a field of an unexpected type is
// read as absent rather than making the whole file unreadable. Only pid and
// sessionId decide whether a file can be read (issue #313).
func TestBuildTasks_AFieldOfAnUnexpectedTypeIsReadAsAbsent(t *testing.T) {
	raw := fixtureRaw{
		Now: hostNow,
		StateFiles: []stateFile{{Name: "5.json", Data: []byte(
			`{"pid":5,"sessionId":"sess-a","cwd":7,"status":["busy"],"waitingFor":{},"statusUpdatedAt":"x"}`)}},
		Processes: []process{claudeProc(5, 1)},
	}.snapshot()
	tasks, unreadable, _ := buildTasksWithDiagnostics("", raw, collectedAt)
	assert.Empty(t, unreadable)
	require.Len(t, tasks, 1)
	assert.Equal(t, "local:claude:sess-a", tasks[0].ID)
	assert.Equal(t, domainagent.StateUnknown, tasks[0].State)
	assert.Empty(t, tasks[0].CWD)
	assert.Nil(t, tasks[0].StatusSince)
}

// Each unreadable state file is reported with why it could not be read and
// what was found, so the operator can compare it with what panemux reads.
func TestBuildTasks_UnreadableStateFilesAreReportedWithTheirReason(t *testing.T) {
	long := strings.Repeat("a", 300)
	cases := []struct {
		name       string
		data       string
		wantReason UnreadableReason
		wantDetail string
	}{
		{"truncated", "{", UnreadableNotJSON, "unexpected end of JSON input"},
		{"garbage", "x", UnreadableNotJSON, "invalid character 'x' looking for beginning of value"},
		{"an array", "[5]", UnreadableNotJSON, "not a JSON object"},
		{"null", "null", UnreadableNotJSON, "not a JSON object"},
		{"no pid", `{"sessionId":"abc"}`, UnreadableInvalidPID, "pid is missing"},
		{"pid zero", `{"pid":0,"sessionId":"abc"}`, UnreadableInvalidPID, "pid: 0"},
		{"pid negative", `{"pid":-3,"sessionId":"abc"}`, UnreadableInvalidPID, "pid: -3"},
		{"pid null", `{"pid":null,"sessionId":"abc"}`, UnreadableInvalidPID, "pid: null"},
		{"pid a string", `{"pid":"5","sessionId":"abc"}`, UnreadableInvalidPID, `pid: "5"`},
		{"pid a fraction", `{"pid":5.5,"sessionId":"abc"}`, UnreadableInvalidPID, "pid: 5.5"},
		{"both bad reports the pid", `{"sessionId":"../x"}`, UnreadableInvalidPID, "pid is missing"},
		{"no session id", `{"pid":5}`, UnreadableInvalidSessionID, "sessionId is missing"},
		{"empty session id", `{"pid":5,"sessionId":""}`, UnreadableInvalidSessionID, `sessionId: ""`},
		{"session id a path", `{"pid":5,"sessionId":"../x"}`, UnreadableInvalidSessionID, `sessionId: "../x"`},
		{"session id a number", `{"pid":5,"sessionId":7}`, UnreadableInvalidSessionID, "sessionId: 7"},
		{"session id too long is cut", `{"pid":5,"sessionId":"` + long + `/"}`, UnreadableInvalidSessionID,
			`sessionId: "` + strings.Repeat("a", maxUnreadableDetail-len(`sessionId: "`)-1) + "…"},
		{"a newline in the value is not passed on", "{\"pid\":5,\"sessionId\":{\"a\":\n1}}", UnreadableInvalidSessionID,
			"sessionId: {\"a\":\ufffd1}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := fixtureRaw{
				Now:        hostNow,
				StateFiles: []stateFile{{Name: "5.json", Data: []byte(tc.data)}},
				Processes:  []process{claudeProc(5, 1)},
			}.snapshot()
			_, unreadable, _ := buildTasksWithDiagnostics("", raw, collectedAt)
			require.Len(t, unreadable, 1)
			assert.Equal(t, "5.json", unreadable[0].File)
			assert.Equal(t, tc.wantReason, unreadable[0].Reason)
			assert.Equal(t, tc.wantDetail, unreadable[0].Detail)
			assert.LessOrEqual(t, utf8.RuneCountInString(unreadable[0].Detail), maxUnreadableDetail)
		})
	}
}

// The process column of the diagnostics: the pid in the file name and where
// it runs, or nothing when the name carries no pid. A file whose pid is no
// longer a claude process is a leftover, as before, and is not reported.
func TestBuildTasks_UnreadableStateFileProcess(t *testing.T) {
	raw := fixtureRaw{
		Now: hostNow,
		StateFiles: []stateFile{
			{Name: "5.json", Data: []byte("{")},
			{Name: "6.json", Data: []byte("{")},
			{Name: "8.json", Data: []byte("{")},
			{Name: "9.json", Data: []byte("{")},
			{Name: "odd.json", Data: []byte("{")},
			{Name: "0.json", Data: []byte("{")},
		},
		Processes: []process{
			claudeProc(5, 4), {PID: 4, PPID: 1, Command: "bash"},
			claudeProc(6, 1),
			{PID: 8, PPID: 1, Command: "vim"},
		},
		TmuxPanes: []tmuxPane{{PanePID: 4, Session: "work"}},
	}.snapshot()
	_, unreadable, _ := buildTasksWithDiagnostics("gpu-1", raw, collectedAt)
	tmux := Location{Kind: LocationTmux, TmuxSession: "work", Attachable: true}
	outside := Location{Kind: LocationOutside}
	assert.Equal(t, []UnreadableStateFile{
		{SourceName: "0.json", File: "0.json", Reason: UnreadableNotJSON, Detail: "unexpected end of JSON input"},
		{
			SourceName: "5.json", File: "5.json", Reason: UnreadableNotJSON, Detail: "unexpected end of JSON input",
			PID: 5, Location: &tmux,
		},
		{
			SourceName: "6.json", File: "6.json", Reason: UnreadableNotJSON, Detail: "unexpected end of JSON input",
			PID: 6, Location: &outside,
		},
		{SourceName: "odd.json", File: "odd.json", Reason: UnreadableNotJSON, Detail: "unexpected end of JSON input"},
	}, unreadable, "8 is not claude and 9 is gone: both are leftovers")
}

// A file name is a value from the host: it reaches the API and the log only
// without control characters and within a bound.
func TestBuildTasks_UnreadableStateFileNameIsBounded(t *testing.T) {
	raw := fixtureRaw{
		Now: hostNow,
		StateFiles: []stateFile{
			{Name: "a\x1b[31m\u202e.json", Data: []byte("{")},
			{Name: strings.Repeat("b", 300) + ".json", Data: []byte("{")},
			{Name: strings.Repeat("c", maxUnreadableFileName-len(".json")) + ".json", Data: []byte("{")},
		},
	}.snapshot()
	_, unreadable, _ := buildTasksWithDiagnostics("", raw, collectedAt)
	require.Len(t, unreadable, 3)
	assert.Equal(t, "a\ufffd[31m\ufffd.json", unreadable[0].File)
	assert.Equal(t, strings.Repeat("b", maxUnreadableFileName-1)+"…", unreadable[1].File)
	assert.Equal(t, strings.Repeat("c", maxUnreadableFileName-len(".json"))+".json", unreadable[2].File,
		"a name exactly at the bound is kept whole")
}

// The file that loses a tie between two live files for one session still
// describes its process, which is therefore not listed again as a claude
// process that no state file names — even when the file is not named after
// its pid.
func TestBuildTasks_ALosingStateFileStillExplainsItsProcess(t *testing.T) {
	raw := fixtureRaw{
		Now: 2,
		StateFiles: []stateFile{
			{Name: "a.json", Data: []byte(`{"pid":10,"sessionId":"same","status":"idle","statusUpdatedAt":1000}`)},
			{Name: "b.json", Data: []byte(`{"pid":11,"sessionId":"same","status":"busy","statusUpdatedAt":2000}`)},
		},
		Processes: []process{claudeProc(10, 1), claudeProc(11, 1)},
	}.snapshot()
	tasks := buildTasks("", raw, collectedAt)
	require.Len(t, tasks, 1)
	assert.Equal(t, "local:claude:same", tasks[0].ID)
}

func TestBuildTasks_UnreadableStateFileWithoutALiveProcess(t *testing.T) {
	for _, name := range []string{"5.json", "odd.json", "0.json", "7.txt"} {
		t.Run(name+" is not a task", func(t *testing.T) {
			raw := fixtureRaw{Now: hostNow, StateFiles: []stateFile{{Name: name, Data: []byte("{")}}}.snapshot()
			assert.Empty(t, buildTasks("", raw, collectedAt))
		})
	}
}

// A running claude process that no state file describes — the files moved
// or stopped being written — is shown as running with an unknown state, not
// as stopped, and the conversation log it is most likely writing (the
// newest one in its directory) is not listed as a second, stopped card.
func TestBuildTasks_ClaudeProcessWithoutAStateFileIsUnknownNotStopped(t *testing.T) {
	raw := fixtureRaw{
		Now: hostNow,
		Processes: []process{
			{PID: 6, PPID: 1, Command: "bash"},
			claudeProc(7, 6),
			{PID: 8, PPID: 6, Command: "claude -p summarize"},
		},
		TmuxPanes:   []tmuxPane{{PanePID: 6, Session: "work"}},
		ProcessCWDs: map[int]string{7: "/workspace/user/project", 8: "/workspace/user/project"},
		Transcripts: []transcript{
			{ModTime: hostNow - 10, SessionID: "current", CWD: "/workspace/user/project"},
			{ModTime: hostNow - 3600, SessionID: "earlier", CWD: "/workspace/user/project"},
			{ModTime: hostNow - 20, SessionID: "elsewhere", CWD: "/workspace/user/other"},
		},
	}.snapshot()
	tasks := buildTasks("", raw, collectedAt)

	ids := []string{}
	for _, task := range tasks {
		ids = append(ids, task.ID+"="+string(task.State))
	}
	assert.Equal(t, []string{
		"local:claude:pid-7=unknown",
		"local:claude:elsewhere=stop",
		"local:claude:earlier=stop",
	}, ids, "claude -p is headless and not a task; the newest log in pid 7's directory is its own")

	orphan := findTask(t, tasks, "local:claude:pid-7")
	assert.Equal(t, 7, orphan.PID)
	assert.Equal(t, "/workspace/user/project", orphan.CWD)
	assert.Equal(t, Location{Kind: LocationTmux, TmuxSession: "work", Attachable: true}, orphan.Location)
}

// The review's second case: a session whose state file is corrupt is one
// card, not an unknown card plus a stopped one.
func TestBuildTasks_UnreadableStateFileClaimsItsNewestLog(t *testing.T) {
	raw := fixtureRaw{
		Now:         hostNow,
		StateFiles:  []stateFile{{Name: "7.json", Data: []byte("{")}},
		Processes:   []process{claudeProc(7, 1)},
		ProcessCWDs: map[int]string{7: "/workspace/user/project"},
		Transcripts: []transcript{{ModTime: hostNow - 10, SessionID: "abc", CWD: "/workspace/user/project"}},
	}.snapshot()
	tasks := buildTasks("", raw, collectedAt)
	require.Len(t, tasks, 1)
	assert.Equal(t, "local:claude:pid-7", tasks[0].ID)
}

func TestIsClaudeProcess(t *testing.T) {
	cases := map[string]bool{
		"claude":                          true,
		"claude --resume abc":             true,
		"/usr/local/bin/claude --verbose": true,
		"/workspace/user/.local/share/claude/versions/2.1.282":        true,
		"node /usr/lib/node_modules/@anthropic-ai/claude-code/cli.js": true,
		"/usr/bin/bun /opt/claude-code/cli.js":                        true,
		"less /workspace/user/.claude/projects/x/abc.jsonl":           false,
		"tail -f /workspace/user/.claude/sessions/7.json":             false,
		"vim claude":                         false,
		"/usr/bin/claude-notes":              false,
		"node /workspace/user/app/server.js": false,
		"node":                               false,
		"":                                   false,
	}
	for command, want := range cases {
		assert.Equal(t, want, claudedriver.IsClaudeProcess(command, ""), command)
	}

	const desktopCLI = "/Users/demo/Library/Application Support/Claude/claude-code-fixed/a/" +
		"claude.app/Contents/MacOS/claude"
	const helper = "/Applications/Claude.app/Contents/Frameworks/Claude Helper.app/Contents/MacOS/Claude Helper"
	assert.True(t, claudedriver.IsClaudeProcess(desktopCLI+" --args-from-env", desktopCLI), "desktop Claude Code")
	assert.False(t, claudedriver.IsClaudeProcess(helper+" --type=renderer", helper), "desktop application helper")
}

// Observed on macOS: `/resume` keeps the process and its <pid>.json, and
// rewrites the file's sessionId to the resumed session. The session switched
// away from then has a log and no live file, so it is stopped; the resumed one
// runs where the process runs.
func TestBuildTasks_ResumeSwitchesTheTaskInPlace(t *testing.T) {
	raw := fixtureRaw{
		Now:        hostNow,
		StateFiles: []stateFile{{Name: "48471.json", Data: stateJSON(48471, "resumed", "idle")}},
		Processes:  []process{{PID: 48000, PPID: 1, Command: "-zsh"}, {PID: 48471, PPID: 48000, Command: "claude"}},
		TmuxPanes:  []tmuxPane{{PanePID: 48000, Session: "work"}},
		Transcripts: []transcript{
			{ModTime: hostNow - 5, SessionID: "resumed", CWD: "/workspace/user/project"},
			{ModTime: hostNow - 60, SessionID: "started-with", CWD: "/workspace/user/project"},
		},
	}.snapshot()
	tasks := buildTasks("", raw, collectedAt)
	require.Len(t, tasks, 2)

	resumed := findTask(t, tasks, "local:claude:resumed")
	assert.Equal(t, domainagent.StateIdle, resumed.State)
	assert.Equal(t, 48471, resumed.PID)
	assert.Equal(t, Location{Kind: LocationTmux, TmuxSession: "work", Attachable: true}, resumed.Location)

	assert.Equal(t, domainagent.StateStop, findTask(t, tasks, "local:claude:started-with").State)
}

func TestBuildTasks_TwoLiveFilesForOneSessionKeepTheNewest(t *testing.T) {
	older := []byte(`{"pid":10,"sessionId":"same","status":"idle","statusUpdatedAt":1000}`)
	newer := []byte(`{"pid":11,"sessionId":"same","status":"busy","statusUpdatedAt":2000}`)
	for name, files := range map[string][]stateFile{
		"newer last":  {{Name: "10.json", Data: older}, {Name: "11.json", Data: newer}},
		"newer first": {{Name: "11.json", Data: newer}, {Name: "10.json", Data: older}},
	} {
		t.Run(name, func(t *testing.T) {
			raw := fixtureRaw{
				Now:        2,
				StateFiles: files,
				Processes:  []process{claudeProc(10, 1), claudeProc(11, 1)},
			}.snapshot()
			tasks := buildTasks("", raw, collectedAt)
			require.Len(t, tasks, 1)
			assert.Equal(t, 11, tasks[0].PID)
			assert.Equal(t, domainagent.StateBusy, tasks[0].State)
		})
	}
}

// Two live files for one session updated at the same moment keep the first
// the host listed, so the board does not flip between them.
func TestBuildTasks_ATieBetweenLiveFilesKeepsTheFirstListed(t *testing.T) {
	first := []byte(`{"pid":10,"sessionId":"same","status":"idle","statusUpdatedAt":1000}`)
	second := []byte(`{"pid":11,"sessionId":"same","status":"busy","statusUpdatedAt":1000}`)
	raw := fixtureRaw{
		Now:        2,
		StateFiles: []stateFile{{Name: "10.json", Data: first}, {Name: "11.json", Data: second}},
		Processes:  []process{claudeProc(10, 1), claudeProc(11, 1)},
	}.snapshot()
	tasks := buildTasks("", raw, collectedAt)
	require.Len(t, tasks, 1)
	assert.Equal(t, 10, tasks[0].PID)
}

func TestBuildTasks_StatusSinceFallsBackAndIsNeverInTheFuture(t *testing.T) {
	cases := map[string]struct {
		want *time.Time
		data []byte
	}{
		"statusUpdatedAt": {
			data: []byte(`{"pid":1,"sessionId":"s","status":"idle","statusUpdatedAt":1000,"updatedAt":1500,"startedAt":500}`),
			want: ptrTime(collectedAt.Add(-1 * time.Second)),
		},
		"updatedAt when status time is missing": {
			data: []byte(`{"pid":1,"sessionId":"s","status":"idle","updatedAt":1500,"startedAt":500}`),
			want: ptrTime(collectedAt.Add(-500 * time.Millisecond)),
		},
		"startedAt as the last resort": {
			data: []byte(`{"pid":1,"sessionId":"s","status":"idle","startedAt":500}`),
			want: ptrTime(collectedAt.Add(-1500 * time.Millisecond)),
		},
		"no time at all": {
			data: []byte(`{"pid":1,"sessionId":"s","status":"idle"}`),
			want: nil,
		},
		"a host clock behind its own file is clamped to now": {
			data: []byte(`{"pid":1,"sessionId":"s","status":"idle","statusUpdatedAt":9000}`),
			want: ptrTime(collectedAt),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			raw := fixtureRaw{
				Now:        2, // host clock: 2000 ms
				StateFiles: []stateFile{{Name: "1.json", Data: tc.data}},
				Processes:  []process{claudeProc(1, 0)},
			}.snapshot()
			tasks := buildTasks("", raw, collectedAt)
			require.Len(t, tasks, 1)
			assert.Equal(t, tc.want, tasks[0].StatusSince)
		})
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

func TestBuildTasks_LocationFollowsTheParentChainToATmuxPane(t *testing.T) {
	cases := map[string]struct {
		want  Location
		procs []process
		panes []tmuxPane
	}{
		"agent is the pane process itself": {
			procs: []process{claudeProc(50, 1)},
			panes: []tmuxPane{{PanePID: 50, Session: "task-7c21"}},
			want:  Location{Kind: LocationTmux, TmuxSession: "task-7c21", Attachable: true},
		},
		"agent is a grandchild of the pane shell": {
			procs: []process{{PID: 40, PPID: 1, Command: "-zsh"}, {PID: 45, PPID: 40, Command: "npx"}, claudeProc(50, 45)},
			panes: []tmuxPane{{PanePID: 40, Session: "docs"}},
			want:  Location{Kind: LocationTmux, TmuxSession: "docs", Attachable: true},
		},
		"session name a pane cannot attach to": {
			procs: []process{claudeProc(50, 40), {PID: 40, PPID: 1, Command: "bash"}},
			panes: []tmuxPane{{PanePID: 40, Session: "my work"}},
			want:  Location{Kind: LocationTmux, TmuxSession: "my work", Attachable: false},
		},
		"no tmux ancestor": {
			procs: []process{{PID: 40, PPID: 1, Command: "bash"}, claudeProc(50, 40)},
			panes: []tmuxPane{{PanePID: 41, Session: "other"}},
			want:  Location{Kind: LocationOutside},
		},
		"no tmux at all": {
			procs: []process{claudeProc(50, 1)},
			want:  Location{Kind: LocationOutside},
		},
		"a parent cycle ends the walk": {
			procs: []process{{PID: 40, PPID: 50, Command: "bash"}, claudeProc(50, 40)},
			want:  Location{Kind: LocationOutside},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			raw := fixtureRaw{
				Now:        hostNow,
				StateFiles: []stateFile{{Name: "50.json", Data: stateJSON(50, "sess", "busy")}},
				Processes:  tc.procs,
				TmuxPanes:  tc.panes,
			}.snapshot()
			tasks := buildTasks("", raw, collectedAt)
			require.Len(t, tasks, 1)
			assert.Equal(t, tc.want, tasks[0].Location)
		})
	}
}

// An agent outside tmux reports the pane its environment names (issue #254):
// a claude task with a state file, a claude process no state file names, and
// a codex process alike. Under tmux the tmux session identifies the pane and
// the variable is ignored: tmux panes inherit the environment of whatever
// started the tmux server, not of a panemux pane.
func TestBuildTasks_LocationCarriesThePaneIDOfAnAgentOutsideTmux(t *testing.T) {
	raw := fixtureRaw{
		Now: hostNow,
		StateFiles: []stateFile{
			{Name: "50.json", Data: stateJSON(50, "outside", "busy")},
			{Name: "60.json", Data: stateJSON(60, "inside", "busy")},
		},
		Processes: []process{
			{PID: 40, PPID: 1, Command: "-zsh"},
			claudeProc(50, 40),
			{PID: 55, PPID: 1, Command: "bash"},
			claudeProc(60, 55),
			claudeProc(70, 40),
			{PID: 80, PPID: 40, Command: "codex"},
			claudeProc(90, 40),
		},
		TmuxPanes:   []tmuxPane{{PanePID: 55, Session: "work"}},
		ProcessCWDs: map[int]string{70: "/workspace/user/project"},
		PaneIDs: map[int]string{
			// The shell's own variable is not the agent's: only the agent's
			// process is read.
			40: "pane-shell",
			50: "pane-a",
			60: "pane-in-tmux",
			70: "pane-b",
			80: "pane-c",
		},
	}.snapshot()
	tasks := buildTasks("", raw, collectedAt)

	assert.Equal(t, Location{Kind: LocationOutside, PaneID: "pane-a"}, findTask(t, tasks, "local:claude:outside").Location)
	assert.Equal(t, Location{Kind: LocationTmux, TmuxSession: "work", Attachable: true},
		findTask(t, tasks, "local:claude:inside").Location)
	assert.Equal(t, Location{Kind: LocationOutside, PaneID: "pane-b"}, findTask(t, tasks, "local:claude:pid-70").Location)
	assert.Equal(t, Location{Kind: LocationOutside, PaneID: "pane-c"}, findTask(t, tasks, "local:codex:pid-80").Location)
	assert.Equal(t, Location{Kind: LocationOutside}, findTask(t, tasks, "local:claude:pid-90").Location,
		"an agent whose environment names no pane")
}

// The walk up the process tree stops after maxParentWalk processes, which is
// far deeper than any real tree; a tmux pane further up than that is not found.
func TestBuildTasks_LocationWalksAtMostMaxParentWalkProcesses(t *testing.T) {
	chain := func(depth int) rawSnapshot {
		// pid 1000 is the agent; each parent is pid+1; the tmux pane's process
		// is `depth` steps above the agent.
		procs := []process{claudeProc(1000, 1001)}
		for i := 1; i < depth; i++ {
			procs = append(procs, process{PID: 1000 + i, PPID: 1001 + i, Command: "sh"})
		}
		procs = append(procs, process{PID: 1000 + depth, PPID: 1, Command: "bash"})
		return fixtureRaw{
			Now:        hostNow,
			StateFiles: []stateFile{{Name: "1000.json", Data: stateJSON(1000, "deep", "busy")}},
			Processes:  procs,
			TmuxPanes:  []tmuxPane{{PanePID: 1000 + depth, Session: "far"}},
		}.snapshot()
	}

	within := buildTasks("", chain(maxParentWalk-1), collectedAt)
	require.Len(t, within, 1)
	assert.Equal(t, LocationTmux, within[0].Location.Kind)

	beyond := buildTasks("", chain(maxParentWalk), collectedAt)
	require.Len(t, beyond, 1)
	assert.Equal(t, LocationOutside, beyond[0].Location.Kind)
}

// Location resolution is lazy: an ordinary deep process tree must not pay
// for the tmux ancestor walk before a driver actually returns a session.
func TestTaskBuilder_ResolvesLocationsOnlyForSessions(t *testing.T) {
	procs := make([]process, 0, 201)
	for i := 0; i < 200; i++ {
		pid := 1000 + i
		ppid := 1
		if i > 0 {
			ppid = pid - 1
		}
		procs = append(procs, process{PID: pid, PPID: ppid, Command: "bash"})
	}
	procs = append(procs, claudeProc(2000, 1199))
	raw := fixtureRaw{Now: hostNow, Processes: procs}.snapshot()

	builder := newTaskBuilder(agent.Registrations(), "", raw, collectedAt)

	live := builder.liveTasks()

	require.Len(t, live, 1)
	assert.Len(t, builder.locationCache, 1)
	assert.Contains(t, builder.locationCache, 2000)
}

// Checked against `codex --help` of codex-cli 0.157.0: with no subcommand the
// arguments start the interactive TUI (a prompt included), `resume` and
// `fork` reopen an interactive session, and every other subcommand is not
// interactive. Options that take a value are skipped with their value.
func TestIsInteractiveCodex(t *testing.T) {
	cases := map[string]bool{
		"codex":                               true,
		"/usr/local/bin/codex --model gpt-5":  true,
		"codex please exec the migration":     true,
		"codex resume --last":                 true,
		"codex fork":                          true,
		"codex -m o3 exec":                    false,
		"codex -c model=o3 app-server":        false,
		"codex --config=model=o3 exec":        false,
		"codex -C /workspace/user/api resume": true,
		"codex --search review":               false,
		"codex -- exec":                       true,
		"codex exec do-something":             false,
		"codex e do-something":                false,
		"/usr/local/bin/codex app-server":     false,
		"codex mcp-server":                    false,
		"codex mcp list":                      false,
		"codex login":                         false,
		"vim codex":                           false,
		"node /usr/lib/node_modules/@openai/codex/bin/codex.js": false,
	}
	for command, want := range cases {
		assert.Equal(t, want, codexdriver.IsInteractiveCodex(command, ""), command)
	}

	const spacedCLI = "/Users/demo/home dir with spaces/.local/bin/codex"
	const helper = "/Applications/ChatGPT.app/Contents/Frameworks/" +
		"Codex Framework.framework/Versions/A/Helpers/Codex (Aperitif).app/Contents/MacOS/Codex (Aperitif)"
	assert.True(t, codexdriver.IsInteractiveCodex(spacedCLI, spacedCLI), "codex below a path with spaces")
	assert.False(t, codexdriver.IsInteractiveCodex(spacedCLI+" exec fix it", spacedCLI),
		"exec remains headless after the spaced path")
	assert.False(t, codexdriver.IsInteractiveCodex(helper+" --type=utility", helper), "desktop application helper")
}

func TestBuildTasks_CodexProcessesAreRunningTasks(t *testing.T) {
	raw := fixtureRaw{
		Now: hostNow,
		Processes: []process{
			{PID: 30, PPID: 1, Command: "bash"},
			{PID: 31, PPID: 30, Command: "/usr/local/bin/codex --model gpt"},
			{PID: 32, PPID: 30, Command: "codex exec do-something"},
			{PID: 33, PPID: 30, Command: "vim codex"},
		},
		TmuxPanes:   []tmuxPane{{PanePID: 30, Session: "api"}},
		ProcessCWDs: map[int]string{31: "/workspace/user/sample-api"},
	}.snapshot()
	tasks := buildTasks("", raw, collectedAt)
	require.Len(t, tasks, 1, "codex exec is headless and vim is not codex")
	task := tasks[0]
	assert.Equal(t, "local:codex:pid-31", task.ID)
	assert.Equal(t, AgentCodex, task.Agent)
	assert.Equal(t, domainagent.StateRun, task.State)
	assert.Equal(t, 31, task.PID)
	assert.Empty(t, task.SessionID)
	assert.Equal(t, "/workspace/user/sample-api", task.CWD)
	assert.Nil(t, task.StatusSince)
	assert.Equal(t, Location{Kind: LocationTmux, TmuxSession: "api", Attachable: true}, task.Location)
}

func TestBuildTasks_TranscriptsWithoutALiveProcessAreStopped(t *testing.T) {
	raw := fixtureRaw{
		Now:        hostNow,
		StateFiles: []stateFile{{Name: "1.json", Data: stateJSON(1, "live", "busy")}},
		Processes:  []process{claudeProc(1, 0)},
		Transcripts: []transcript{
			{ModTime: hostNow - 60, SessionID: "live", CWD: "/workspace/user/project"},
			{ModTime: hostNow - 7200, SessionID: "stopped", CWD: "/workspace/user/other"},
		},
	}.snapshot()
	tasks := buildTasks("gpu-box", raw, collectedAt)
	require.Len(t, tasks, 2, "a live session is not listed twice")
	assert.Equal(t, domainagent.StateBusy, findTask(t, tasks, "ssh:gpu-box:claude:live").State)

	stopped := findTask(t, tasks, "ssh:gpu-box:claude:stopped")
	assert.Equal(t, domainagent.StateStop, stopped.State)
	assert.Equal(t, "stopped", stopped.SessionID)
	assert.Equal(t, "/workspace/user/other", stopped.CWD)
	assert.Zero(t, stopped.PID)
	assert.Equal(t, Location{Kind: LocationNone}, stopped.Location)
	require.NotNil(t, stopped.StatusSince)
	assert.Equal(t, collectedAt.Add(-2*time.Hour), *stopped.StatusSince)
	assert.Nil(t, stopped.StartedAt)
}

func TestBuildTasks_StoppedTasksAreCappedNewestFirst(t *testing.T) {
	var transcripts []transcript
	// Oldest first on input, to show the cap keeps the newest regardless.
	for i := 0; i < maxStoppedTasks+10; i++ {
		transcripts = append(transcripts, transcript{ModTime: int64(i), SessionID: fmt.Sprintf("s%03d", i)})
	}
	tasks := buildTasks("", fixtureRaw{Now: 1000, Transcripts: transcripts}.snapshot(), collectedAt)
	require.Len(t, tasks, maxStoppedTasks)
	assert.Equal(t, fmt.Sprintf("s%03d", maxStoppedTasks+9), tasks[0].SessionID)
	assert.Equal(t, "s010", tasks[len(tasks)-1].SessionID)
}

// Stopped sessions with the same modification time keep the order the host
// listed them in, so the column does not reshuffle between collections.
func TestBuildTasks_StoppedTasksWithEqualTimesKeepTheHostsOrder(t *testing.T) {
	raw := fixtureRaw{Now: 100, Transcripts: []transcript{
		{ModTime: 50, SessionID: "b"},
		{ModTime: 50, SessionID: "a"},
		{ModTime: 50, SessionID: "c"},
	}}.snapshot()
	tasks := buildTasks("", raw, collectedAt)
	ids := []string{}
	for _, task := range tasks {
		ids = append(ids, task.SessionID)
	}
	assert.Equal(t, []string{"b", "a", "c"}, ids)
}

func TestBuildTasks_DuplicateTranscriptsAreListedOnce(t *testing.T) {
	raw := fixtureRaw{Now: 100, Transcripts: []transcript{
		{ModTime: 90, SessionID: "dup", CWD: "/newer"},
		{ModTime: 50, SessionID: "dup", CWD: "/older"},
	}}.snapshot()
	tasks := buildTasks("", raw, collectedAt)
	require.Len(t, tasks, 1)
	assert.Equal(t, "/newer", tasks[0].CWD)
}

func TestBuildTasks_OrderIsLiveFirstThenStoppedNewestFirst(t *testing.T) {
	raw := fixtureRaw{
		Now: hostNow,
		StateFiles: []stateFile{
			{Name: "2.json", Data: stateJSON(2, "b-live", "idle")},
			{Name: "1.json", Data: stateJSON(1, "a-live", "busy")},
		},
		Processes: []process{claudeProc(1, 0), claudeProc(2, 0), {PID: 3, Command: "codex"}},
		Transcripts: []transcript{
			{ModTime: hostNow - 10, SessionID: "newer-stop"},
			{ModTime: hostNow - 20, SessionID: "older-stop"},
		},
	}.snapshot()
	tasks := buildTasks("", raw, collectedAt)
	ids := make([]string, 0, len(tasks))
	for _, task := range tasks {
		ids = append(ids, task.ID)
	}
	assert.Equal(t, []string{
		"local:claude:a-live",
		"local:claude:b-live",
		"local:codex:pid-3",
		"local:claude:newer-stop",
		"local:claude:older-stop",
	}, ids)
}

// Every claude task with a conversation log carries the log's version — its
// modification time and size — which is what a cached summary is keyed on.
func TestBuildTasks_ClaudeTasksCarryTheirLogVersion(t *testing.T) {
	raw := fixtureRaw{
		Now:        hostNow,
		StateFiles: []stateFile{{Name: "1.json", Data: stateJSON(1, "live", "idle")}},
		Processes:  []process{claudeProc(1, 0), {PID: 3, Command: "codex"}},
		Transcripts: []transcript{
			{ModTime: hostNow - 60, SessionID: "live", Size: 4096},
			{ModTime: hostNow - 7200, SessionID: "stopped", Size: 100},
			{ModTime: hostNow - 9000, SessionID: "stopped", Size: 50},
		},
	}.snapshot()
	tasks := buildTasks("", raw, collectedAt)

	assert.Equal(t, &LogVersion{ModTime: hostNow - 60, Size: 4096}, findTask(t, tasks, "local:claude:live").Log)
	assert.Equal(t, &LogVersion{ModTime: hostNow - 7200, Size: 100}, findTask(t, tasks, "local:claude:stopped").Log,
		"the newest log of a session")
	assert.Nil(t, findTask(t, tasks, "local:codex:pid-3").Log)
}

// A running session whose log is not among the collected ones (older than 7
// days, or beyond the newest 100) has no log version and so no summary.
func TestBuildTasks_ALiveSessionWithoutACollectedLogHasNoLogVersion(t *testing.T) {
	raw := fixtureRaw{
		Now:        hostNow,
		StateFiles: []stateFile{{Name: "1.json", Data: stateJSON(1, "live", "idle")}},
		Processes:  []process{claudeProc(1, 0)},
	}.snapshot()
	tasks := buildTasks("", raw, collectedAt)
	assert.Nil(t, findTask(t, tasks, "local:claude:live").Log)
}

// The log version is internal: the API reports a summary, not the log's size.
func TestTask_LogVersionIsNotSerialized(t *testing.T) {
	data, err := json.Marshal(Task{ID: "x", Log: &LogVersion{ModTime: 1, Size: 2}})
	require.NoError(t, err)
	assert.NotContains(t, string(data), "log")
	assert.NotContains(t, string(data), "Log")
}

// Two logs of one session with the same modification time: the one the host
// listed first is the version, as it is the one a stopped task is built from.
func TestBuildTasks_LogVersionOfEqualTimesIsTheFirstListed(t *testing.T) {
	raw := fixtureRaw{Now: hostNow, Transcripts: []transcript{
		{ModTime: hostNow - 60, SessionID: "dup", Size: 100, CWD: "/first"},
		{ModTime: hostNow - 60, SessionID: "dup", Size: 200, CWD: "/second"},
	}}.snapshot()
	task := findTask(t, buildTasks("", raw, collectedAt), "local:claude:dup")
	assert.Equal(t, "/first", task.CWD)
	assert.Equal(t, &LogVersion{ModTime: hostNow - 60, Size: 100}, task.Log)
}

// A task names the session the Workdir capability resolves (issue #375):
// the task board's caller, in a later stage, needs nothing else.
func TestTask_WorkdirSession(t *testing.T) {
	claude := Task{Host: "devbox", Agent: string(agent.Claude), SessionID: "s-1", PID: 42, CWD: "/workspace/user/project"}
	assert.Equal(t, session.WorkdirSession{
		Key: agent.SessionKey{Host: "devbox", Agent: agent.Claude, SessionID: "s-1"},
		PID: 42, CWD: "/workspace/user/project",
	}, workdirSession(claude))

	codex := Task{Agent: string(agent.Codex), SessionID: "0199a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", PID: 7, CWD: "/repo"}
	assert.Equal(t, session.WorkdirSession{
		Key: agent.SessionKey{Agent: agent.Codex, SessionID: "0199a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"},
		PID: 7, CWD: "/repo",
	}, workdirSession(codex))
}
