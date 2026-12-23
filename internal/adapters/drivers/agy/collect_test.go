package agy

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
	agyConversationA = "11111111-1111-4111-8111-111111111111"
	agyConversationB = "22222222-2222-4222-8222-222222222222"
	agyConversationC = "33333333-3333-4333-8333-333333333333"
	agyTestNow       = 1790346631
)

func agyProcess(pid int) ports.Process {
	return ports.Process{
		PID: pid, PPID: 1, Command: "agy", Executable: "/usr/local/bin/agy", Args: []string{"agy"},
	}
}

func agyTranscriptLine(entryType, status, createdAt string, toolNames ...string) string {
	tools := ""
	for i, name := range toolNames {
		if i > 0 {
			tools += ","
		}
		tools += `{"name":"` + name + `","args":{}}`
	}
	line := `{"step_index":7,"type":"` + entryType + `","status":"` + status +
		`","created_at":"` + createdAt + `","source":"MODEL"`
	if toolNames != nil {
		line += `,"tool_calls":[` + tools + `]`
	}
	return line + `}`
}

func agyOpenLine(
	pid int, etime, sessionID, stamp, status, modifiedAt, userInputAt, parentID string,
	notFullyIdle, killed bool, workspaces, transcript string,
) string {
	boolNumber := func(value bool) string {
		if value {
			return "1"
		}
		return "0"
	}
	return strings.Join([]string{
		strconv.Itoa(pid), etime, sessionID, stamp, status, modifiedAt, userInputAt, parentID,
		boolNumber(notFullyIdle), boolNumber(killed), workspaces, transcript,
	}, "\t")
}

func agyStoppedLine(modifiedAt int64, sessionID, stamp, status, workspaces string) string {
	return strings.Join([]string{strconv.FormatInt(modifiedAt, 10), sessionID, stamp, status, workspaces}, "\t")
}

func agyObservation(processes ...ports.Process) ports.HostObservation {
	byPID := map[int]ports.Process{}
	for _, process := range processes {
		byPID[process.PID] = process
	}
	return ports.HostObservation{
		Now: agyTestNow, Processes: processes, ProcessByPID: byPID,
		ProcessCWDs: map[int]string{220: "/workspace/process/cwd"},
	}
}

func agyEvidence(session ports.Session) domainagent.Evidence {
	for _, evidence := range session.Evidence {
		if evidence.Source == domainagent.SourceStateFile {
			return evidence
		}
	}
	return domainagent.Evidence{}
}

func TestCollected_ReadsOpenAndStoppedRows(t *testing.T) {
	transcript := agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")
	collected := &Collected{}
	collected.AddRow("open", agyOpenLine(
		220, "05:00", agyConversationA, "1790346600 4096", "CASCADE_RUN_STATUS_IDLE", "1790346600", "1790346500",
		"", false, false, `["file:///workspace/user/project"]`, transcript,
	))
	collected.AddRow("conversations", agyStoppedLine(
		1790346600, agyConversationB, "1790346590 8192", "CASCADE_RUN_STATUS_IDLE", `["file:///workspace/user/stopped"]`,
	))

	require.Len(t, collected.Open, 1)
	open := collected.Open[0]
	assert.Equal(t, 220, open.PID)
	assert.Equal(t, int64(300), open.Elapsed)
	assert.Equal(t, agyConversationA, open.SessionID)
	assert.Equal(t, int64(1790346600), open.ModTime)
	assert.Equal(t, int64(4096), open.Size)
	assert.Equal(t, "CASCADE_RUN_STATUS_IDLE", open.Summary.Status)
	assert.Equal(t, int64(1790346600), open.Summary.ModifiedAt)
	assert.Equal(t, int64(1790346500), open.Summary.UserInputAt)
	assert.Equal(t, `["file:///workspace/user/project"]`, open.Summary.WorkspaceURIs)
	assert.Equal(t, "PLANNER_RESPONSE", open.Transcript.Type)
	assert.Equal(t, "DONE", open.Transcript.Status)

	require.Len(t, collected.Conversations, 1)
	stopped := collected.Conversations[0]
	assert.Equal(t, agyConversationB, stopped.SessionID)
	assert.Equal(t, int64(1790346600), stopped.ModTime)
	assert.Equal(t, int64(1790346590), stopped.TranscriptModTime)
	assert.Equal(t, int64(8192), stopped.TranscriptSize)
	assert.Equal(t, "CASCADE_RUN_STATUS_IDLE", stopped.Status)
	assert.Equal(t, `["file:///workspace/user/stopped"]`, stopped.WorkspaceURIs)
}

func TestCollected_SkipsMalformedRowsAndReportsThemWithoutHostText(t *testing.T) {
	collected := &Collected{}
	for _, line := range []string{
		"not-a-row",
		agyOpenLine(0, "05:00", agyConversationA, "1 2", "", "", "", "", false, false, "", ""),
		agyOpenLine(220, "05:00", "not-a-uuid", "1 2", "", "", "", "", false, false, "", ""),
		agyOpenLine(220, "bad-time", agyConversationA, "1 2", "", "", "", "", false, false, "", ""),
		agyOpenLine(220, "05:00", agyConversationA, "bad-stamp", "", "", "", "", false, false, "", ""),
		agyStoppedLine(0, "", "1 2", "", ""),
		agyStoppedLine(-1, agyConversationA, "1 2", "", ""),
	} {
		collected.AddRow("open", line)
		collected.AddRow("conversations", line)
	}

	assert.Empty(t, collected.Open)
	assert.Empty(t, collected.Conversations)
	facts := collected.InspectFormats(agyObservation())
	require.NotEmpty(t, facts.Observations)
	for _, observation := range facts.Observations {
		assert.Equal(t, ports.FormatMalformedRow, observation.Kind)
		assert.NotContains(t, observation.Example, "not-a-uuid")
		assert.NotContains(t, observation.Example, "bad-stamp")
	}
}

func TestLiveSessions_ProcessWithoutAConversationRunsByPID(t *testing.T) {
	collected := (&Collected{}).Prepared()
	sessions := collected.LiveSessions(agyObservation(agyProcess(220)))

	require.Len(t, sessions, 1)
	assert.Empty(t, sessions[0].SessionID)
	assert.Equal(t, 220, sessions[0].PID)
	assert.Equal(t, "/workspace/process/cwd", sessions[0].CWD)
	assert.Equal(t, domainagent.ReadingNoSession, agyEvidence(sessions[0]).Reading)
}

func TestLiveSessions_BusyFromSummaryStatusAndNotFullyIdle(t *testing.T) {
	for name, tt := range map[string]struct {
		status       string
		notFullyIdle bool
	}{
		"running":        {"CASCADE_RUN_STATUS_RUNNING", false},
		"busy":           {"CASCADE_RUN_STATUS_BUSY", false},
		"canceling":      {"CASCADE_RUN_STATUS_CANCELING", false},
		"not fully idle": {"", true},
	} {
		t.Run(name, func(t *testing.T) {
			collected := &Collected{}
			collected.AddRow("open", agyOpenLine(
				220, "05:00", agyConversationA, "1790346600 10", tt.status, "1790346600", "1790346500",
				"", tt.notFullyIdle, false, `["file:///workspace/user/project"]`, "",
			))
			sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))

			require.Len(t, sessions, 1)
			evidence := agyEvidence(sessions[0])
			assert.Equal(t, domainagent.ReadingBusy, evidence.Reading)
			assert.Equal(t, agyConversationA, sessions[0].SessionID)
			assert.Equal(t, "/workspace/user/project", sessions[0].CWD)
			assert.Equal(t, int64((agyTestNow-300)*1000), sessions[0].StartedAt)
			assert.Equal(t, &ports.LogVersion{ModTime: 1790346600, Size: 10}, sessions[0].Log)
		})
	}
}

func TestLiveSessions_IdleFromIdleSummaryOrTerminalTranscript(t *testing.T) {
	for name, tt := range map[string]struct {
		status     string
		transcript string
	}{
		"idle summary": {"CASCADE_RUN_STATUS_IDLE", ""},
		"done":         {"", agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")},
		"canceled":     {"", agyTranscriptLine("GENERIC", "CANCELED", "2026-12-23T01:02:03Z")},
		"error":        {"", agyTranscriptLine("GENERIC", "ERROR", "2026-12-23T01:02:03Z")},
	} {
		t.Run(name, func(t *testing.T) {
			collected := &Collected{}
			collected.AddRow("open", agyOpenLine(
				220, "05:00", agyConversationA, "1790346600 10", tt.status, "1790346600", "1790346500",
				"", false, false, "", tt.transcript,
			))
			sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))

			require.Len(t, sessions, 1)
			assert.Equal(t, domainagent.ReadingIdle, agyEvidence(sessions[0]).Reading)
		})
	}
}

func TestLiveSessions_BusyFromRunningTranscriptOrNewUserInput(t *testing.T) {
	for name, transcript := range map[string]string{
		"running transcript": agyTranscriptLine("GENERIC", "RUNNING", "2026-12-23T01:02:03Z"),
		"user input":         agyTranscriptLine("USER_INPUT", "DONE", "2026-12-23T01:02:03Z"),
	} {
		t.Run(name, func(t *testing.T) {
			collected := &Collected{}
			collected.AddRow("open", agyOpenLine(
				220, "05:00", agyConversationA, "1790346600 10", "", "1790346600", "1790346500",
				"", false, false, "", transcript,
			))
			sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))

			require.Len(t, sessions, 1)
			evidence := agyEvidence(sessions[0])
			assert.Equal(t, domainagent.ReadingBusy, evidence.Reading)
			assert.Equal(t, int64(1797987723000), evidence.Since)
		})
	}
}

func TestLiveSessions_WaitingForAskQuestionUsesTheTranscriptTime(t *testing.T) {
	transcript := agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z", "ask_question")
	collected := &Collected{}
	collected.AddRow("open", agyOpenLine(
		220, "05:00", agyConversationA, "1790346600 10", "CASCADE_RUN_STATUS_RUNNING", "1790346600", "1790346500",
		"", false, false, "", transcript,
	))
	sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))

	require.Len(t, sessions, 1)
	evidence := agyEvidence(sessions[0])
	assert.Equal(t, domainagent.ReadingWaiting, evidence.Reading)
	assert.Equal(t, "a question from Antigravity CLI", evidence.WaitingFor)
	assert.Equal(t, "ask_question", evidence.WaitKind)
	assert.Equal(t, int64(1797987723000), evidence.WaitStart)
	assert.Equal(t, int64(1797987723000), evidence.Since)

	agent := domainagent.Reduce(domainagent.SessionObservation{
		Key: domainagent.Key{Host: "", Vendor: AgentID, SessionID: agyConversationA}, Evidence: sessions[0].Evidence,
	})
	assert.Equal(t, domainagent.StateWait, agent.State)
	assert.Equal(t, domainagent.WaitSignature(
		domainagent.Key{Host: "", Vendor: AgentID, SessionID: agyConversationA}, 1797987723000, "ask_question",
	), agent.WaitID)
}

func TestLiveSessions_ChildConversationRowsDoNotBecomeTopLevelTasks(t *testing.T) {
	collected := &Collected{}
	collected.AddRow("open", agyOpenLine(
		220, "05:00", agyConversationC, "1790346600 10", "CASCADE_RUN_STATUS_IDLE", "1790346600", "1790346500",
		agyConversationA, false, false, "", "",
	))
	sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))

	require.Len(t, sessions, 1)
	assert.Empty(t, sessions[0].SessionID)
	assert.Equal(t, domainagent.ReadingNoSession, agyEvidence(sessions[0]).Reading)
}

func TestLiveSessions_DeduplicatesOpenFilesAndPrefersTheTopLevelConversation(t *testing.T) {
	collected := &Collected{}
	for i := 0; i < 2; i++ {
		collected.AddRow("open", agyOpenLine(
			220, "05:00", agyConversationC, "1790346500 10", "CASCADE_RUN_STATUS_IDLE", "1790346500", "",
			agyConversationA, false, false, "", "",
		))
		collected.AddRow("open", agyOpenLine(
			220, "05:00", agyConversationA, "1790346600 20", "CASCADE_RUN_STATUS_IDLE", "1790346600", "",
			"", false, false, "", "",
		))
	}
	sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))

	require.Len(t, sessions, 1)
	assert.Equal(t, agyConversationA, sessions[0].SessionID)
	assert.Equal(t, &ports.LogVersion{ModTime: 1790346600, Size: 20}, sessions[0].Log)
}

func TestCollected_UnknownFormatsAreReportedAndStateIsUnrecognized(t *testing.T) {
	collected := &Collected{}
	collected.AddRow("open", agyOpenLine(
		220, "05:00", agyConversationA, "1790346600 10", "CASCADE_RUN_STATUS_FUTURE", "1790346600", "",
		"", false, false, "", agyTranscriptLine("FUTURE_TYPE", "FUTURE_STATUS", "2026-12-23T01:02:03Z"),
	))
	sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))
	require.Len(t, sessions, 1)
	assert.Equal(t, domainagent.ReadingUnrecognized, agyEvidence(sessions[0]).Reading)

	facts := collected.Prepared().(*Collected).InspectFormats(agyObservation())
	kinds := map[string]bool{}
	for _, observation := range facts.Observations {
		kinds[observation.Kind] = true
		assert.NotContains(t, observation.Example, "content")
	}
	assert.True(t, kinds[ports.FormatUnknownStatus])
	assert.True(t, kinds[ports.FormatUnknownEvent])
}

func TestStoppedSessions_ExcludeLiveAndDuplicateConversations(t *testing.T) {
	collected := &Collected{}
	collected.AddRow("conversations", agyStoppedLine(
		1790346600, agyConversationA, "1790346590 10", "CASCADE_RUN_STATUS_IDLE", `["file:///workspace/user/live"]`,
	))
	collected.AddRow("conversations", agyStoppedLine(
		1790346500, agyConversationB, "1790346490 20", "CASCADE_RUN_STATUS_IDLE",
		`["file:///workspace/user/with%20space","not-a-uri","file:///workspace/user/with%20space"]`,
	))
	collected.AddRow("conversations", agyStoppedLine(
		1790346500, agyConversationB, "1790346490 20", "CASCADE_RUN_STATUS_IDLE", `["file:///workspace/user/duplicate"]`,
	))
	prepared := collected.Prepared()
	live := []ports.Session{{SessionID: agyConversationA}}

	stopped := prepared.StoppedSessions(agyObservation(), live)
	require.Len(t, stopped, 1)
	assert.Equal(t, agyConversationB, stopped[0].SessionID)
	assert.Equal(t, "/workspace/user/with space", stopped[0].CWD)
	assert.Equal(t, int64(1790346500), stopped[0].ModTime)

	version := prepared.LogVersionFor(agyConversationB, nil)
	assert.Equal(t, &ports.LogVersion{ModTime: 1790346490, Size: 20}, version)
	current := &ports.LogVersion{ModTime: 1, Size: 1}
	assert.Same(t, current, prepared.LogVersionFor(agyConversationB, current))
}

func TestAgyCollectSections(t *testing.T) {
	sections := Driver{}.Sections()
	require.Len(t, sections, 2)

	open := sections[0]
	assert.Equal(t, "open", open.Name)
	assert.Equal(t, ports.StageLive, open.Stage)
	assert.False(t, open.Files)
	assert.Contains(t, open.Script, `.gemini/antigravity-cli/presence`)
	assert.Contains(t, open.Script, `.gemini/antigravity-cli/conversations`)
	assert.Contains(t, open.Script, `.gemini/antigravity-cli/brain/$id/.system_generated/logs/transcript.jsonl`)
	assert.Contains(t, open.Script, `sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null | head -n 1`)
	assert.Contains(t, open.Script, `case $id in`)
	assert.Contains(t, open.Script, `parent_conversation_id`)
	assert.Contains(t, open.Script, `not_fully_idle`)

	conversations := sections[1]
	assert.Equal(t, "conversations", conversations.Name)
	assert.Equal(t, ports.StageStopped, conversations.Stage)
	assert.False(t, conversations.Files)
	assert.Contains(t, conversations.Script, `parent_conversation_id = ''`)
	assert.Contains(t, conversations.Script, `strftime('%s', 'now') - 604800`)
	assert.Contains(t, conversations.Script, `ORDER BY last_modified_time DESC LIMIT 100`)
	assert.Contains(t, conversations.Script, `sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null`)

	assert.Equal(t, []string{"agy"}, Driver{}.ProcessHints())
	assert.Contains(t, Driver{}.StateNote(ports.StateNoteInput{State: domainagent.StateWait}), "question")
	assert.Contains(t, Driver{}.StateNote(ports.StateNoteInput{State: domainagent.StateUnknown}), "does not say")
	assert.Empty(t, Driver{}.StateNote(ports.StateNoteInput{State: domainagent.StateStop}))
}

func writeAgyTranscript(t *testing.T, home, sessionID, body string) {
	t.Helper()
	dir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", sessionID, ".system_generated", "logs")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "transcript.jsonl"), []byte(body), 0o600))
}

func createAgySummariesDB(t *testing.T, home string, now int64) {
	t.Helper()
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 is not on PATH")
	}
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	db := filepath.Join(dir, "conversation_summaries.db")
	sql := "CREATE TABLE conversation_summaries (" +
		"conversation_id TEXT PRIMARY KEY, title TEXT NOT NULL DEFAULT '', preview TEXT NOT NULL DEFAULT '', " +
		"step_count INTEGER NOT NULL DEFAULT 0, last_modified_time DATETIME NOT NULL, workspace_uris TEXT NOT NULL, " +
		"status TEXT NOT NULL DEFAULT '', source TEXT NOT NULL DEFAULT '', project_id TEXT NOT NULL DEFAULT '', " +
		"agent_name TEXT NOT NULL DEFAULT '', parent_conversation_id TEXT NOT NULL DEFAULT '', nesting_depth INTEGER NOT NULL DEFAULT 0, " +
		"battle_id TEXT NOT NULL DEFAULT '', winning_conversation_id TEXT NOT NULL DEFAULT '', not_fully_idle NUMERIC NOT NULL DEFAULT 0, " +
		"killed NUMERIC NOT NULL DEFAULT 0, last_user_input_time DATETIME NOT NULL, last_user_input_step_index INTEGER NOT NULL DEFAULT -1, " +
		"app_data_dir TEXT NOT NULL DEFAULT '', raw_summary BLOB, group_id TEXT NOT NULL DEFAULT '');"
	insert := func(id, parent, status, workspaces string, modified int64) {
		sql += fmt.Sprintf("INSERT INTO conversation_summaries(conversation_id,last_modified_time,workspace_uris,status,"+
			"parent_conversation_id,nesting_depth,not_fully_idle,killed,last_user_input_time) VALUES "+
			"('%s',datetime(%d,'unixepoch'),'%s','%s','%s',0,0,0,datetime(%d,'unixepoch'));",
			id, modified, workspaces, status, parent, modified)
	}
	insert(agyConversationA, "", "CASCADE_RUN_STATUS_IDLE", `["file:///workspace/user/project"]`, now-30)
	insert(agyConversationB, "", "CASCADE_RUN_STATUS_IDLE", `["file:///workspace/user/stopped"]`, now-60)
	insert(agyConversationC, agyConversationA, "CASCADE_RUN_STATUS_IDLE", `["file:///workspace/user/child"]`, now-20)
	insert("44444444-4444-4444-8444-444444444444", "", "CASCADE_RUN_STATUS_IDLE", `["file:///workspace/user/stale"]`, now-800000)
	out, err := exec.Command(sqlite, db, sql).CombinedOutput() //nolint:gosec // this test's own database
	require.NoError(t, err, string(out))
}

func TestRunLocal_AgyConversationsSectionReadsTheSummaryDatabase(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	now := time.Now().Unix()
	createAgySummariesDB(t, home, now)
	writeAgyTranscript(t, home, agyConversationA, agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")+"\n")
	writeAgyTranscript(t, home, agyConversationB, agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")+"\n")

	script := `if stat -c %Y / >/dev/null 2>&1; then
	mtime() { stat -c '%Y %s' "$1"; }
else
	mtime() { stat -f '%m %z' "$1"; }
fi
` + agyConversationsScript
	out, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	lines := nonEmptyLines(string(out))
	require.Len(t, lines, 2)
	assert.Contains(t, lines[0], agyConversationA)
	assert.Contains(t, lines[1], agyConversationB)
	assert.NotContains(t, string(out), agyConversationC, "child conversations are not top-level tasks")
	assert.NotContains(t, string(out), "44444444-4444-4444-8444-444444444444", "the window is seven days")
	for _, line := range lines {
		assert.Len(t, strings.SplitN(line, "\t", 5), 5)
	}
}

func nonEmptyLines(output string) []string {
	var lines []string
	for _, line := range strings.Split(strings.TrimSuffix(output, "\n"), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
