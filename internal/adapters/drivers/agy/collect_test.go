package agy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/cachedir"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/homedir"
	"panemux/internal/ports"
)

const agyTestNow = 1790346631

func agyProcess(pid int) ports.Process {
	return ports.Process{
		PID: pid, PPID: 1, Command: "agy", Executable: "/usr/local/bin/agy", Args: []string{"agy"},
	}
}

func agyTranscriptLine(entryType, status, createdAt string, toolNames ...string) string {
	var tools strings.Builder
	for i, name := range toolNames {
		if i > 0 {
			tools.WriteString(",")
		}
		tools.WriteString(`{"name":"` + name + `","args":{}}`)
	}
	line := `{"step_index":7,"type":"` + entryType + `","status":"` + status +
		`","created_at":"` + createdAt + `","source":"MODEL"`
	if toolNames != nil {
		line += `,"tool_calls":[` + tools.String() + `]`
	}
	return line + `}`
}

// agyOpenLine is one row of agy/open: pid, conversation ID, transcript stamp,
// summary status and modification time, parent ID, not_fully_idle,
// killed, workspace JSON and the transcript's last line.
func agyOpenLine(
	pid int, sessionID, stamp, status, modifiedAt, parentID string,
	notFullyIdle, killed bool, workspaces, transcript string,
) string {
	boolNumber := func(value bool) string {
		if value {
			return "1"
		}
		return "0"
	}
	return strings.Join([]string{
		strconv.Itoa(pid), sessionID, stamp, status, modifiedAt, parentID,
		boolNumber(notFullyIdle), boolNumber(killed), workspaces, transcript,
	}, "\t")
}

func agyStoppedLine(modifiedAt int64, sessionID, stamp, workspaces string) string {
	return strings.Join([]string{strconv.FormatInt(modifiedAt, 10), sessionID, stamp, workspaces}, "\t")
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

func agyLiveSession(t *testing.T, row string) ports.Session {
	t.Helper()
	collected := &Collected{}
	collected.AddRow(agySectionOpen, row)
	sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))
	require.Len(t, sessions, 1)
	return sessions[0]
}

func TestCollected_ReadsOpenAndStoppedRows(t *testing.T) {
	transcript := agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")
	collected := &Collected{}
	collected.AddRow(agySectionOpen, agyOpenLine(
		220, agyConversationA, "1790346600 4096", "CASCADE_RUN_STATUS_IDLE", "1790346600",
		"", false, false, `["file:///workspace/user/project"]`, transcript,
	))
	collected.AddRow(agySectionConversations, agyStoppedLine(
		1790346600, agyConversationB, "1790346590 8192", `["file:///workspace/user/stopped"]`,
	))

	require.Len(t, collected.Open, 1)
	open := collected.Open[0]
	assert.Equal(t, 220, open.PID)
	assert.Equal(t, agyConversationA, open.SessionID)
	assert.Equal(t, int64(1790346600), open.ModTime)
	assert.Equal(t, int64(4096), open.Size)
	assert.Equal(t, "CASCADE_RUN_STATUS_IDLE", open.Summary.Status)
	assert.Equal(t, int64(1790346600), open.Summary.ModifiedAt)
	assert.Equal(t, `["file:///workspace/user/project"]`, open.Summary.WorkspaceURIs)
	assert.Equal(t, "PLANNER_RESPONSE", open.Transcript.Type)
	assert.Equal(t, "DONE", open.Transcript.Status)

	require.Len(t, collected.Conversations, 1)
	stopped := collected.Conversations[0]
	assert.Equal(t, agyConversationB, stopped.SessionID)
	assert.Equal(t, int64(1790346600), stopped.ModTime)
	assert.Equal(t, int64(1790346590), stopped.TranscriptModTime)
	assert.Equal(t, int64(8192), stopped.TranscriptSize)
	assert.Equal(t, `["file:///workspace/user/stopped"]`, stopped.WorkspaceURIs)
}

func TestCollected_KeepsOnlyIdentifiableMalformedOpenRowsAndReportsThemWithoutHostText(t *testing.T) {
	collected := &Collected{}
	for _, line := range []string{
		"not-a-row",
		agyOpenLine(0, agyConversationA, "1 2", "", "", "", false, false, "", ""),
		agyOpenLine(220, "not-a-uuid", "1 2", "", "", "", false, false, "", ""),
		agyOpenLine(220, agyConversationA, "bad-stamp", "", "", "", false, false, "", ""),
		agyOpenLine(220, agyConversationA, "1 2", "", "bad", "", false, false, "", ""),
		agyOpenLine(220, agyConversationA, "1 2", "", "", "bad", false, false, "", ""),
		agyOpenLine(220, agyConversationA, "1 2", "", "", "bad-parent", false, false, "", ""),
		agyStoppedLine(0, agyConversationA, "1 2", ""),
		agyStoppedLine(-1, agyConversationA, "1 2", ""),
		agyStoppedLine(2, "not-a-uuid", "1 2", ""),
		agyStoppedLine(2, agyConversationA, "bad-stamp", ""),
	} {
		collected.AddRow(agySectionOpen, line)
		collected.AddRow(agySectionConversations, line)
	}

	require.Len(t, collected.Open, 5, "bad metadata stays attached to its pid and conversation as unknown")
	for _, row := range collected.Open {
		assert.True(t, row.Malformed)
	}
	assert.Empty(t, collected.Conversations)
	facts := collected.Prepared().(*Collected).InspectFormats(agyObservation())
	require.NotEmpty(t, facts.Observations)
	for _, observation := range facts.Observations {
		assert.Equal(t, ports.FormatMalformedRow, observation.Kind)
		assert.NotContains(t, observation.Example, "not-a-uuid")
		assert.NotContains(t, observation.Example, "bad-stamp")
	}
}

func TestCollected_RejectsMalformedTranscriptJSON(t *testing.T) {
	collected := &Collected{}
	collected.AddRow(agySectionOpen, agyOpenLine(
		220, agyConversationA, "1 2", "", "", "", false, false, "", `{"type":`,
	))

	require.Len(t, collected.Open, 1)
	assert.False(t, collected.Open[0].Transcript.Valid)
	facts := collected.InspectFormats(agyObservation())
	require.Len(t, facts.Observations, 1)
	assert.Equal(t, ports.FormatObservation{
		Kind: ports.FormatMalformedRow, Example: "agy/open transcript: malformed JSON",
	}, facts.Observations[0])
}

func TestLiveSessions_ProcessWithoutAConversationRunsByPID(t *testing.T) {
	sessions := (&Collected{}).Prepared().LiveSessions(agyObservation(agyProcess(220)))

	require.Len(t, sessions, 1)
	assert.Empty(t, sessions[0].SessionID)
	assert.Equal(t, 220, sessions[0].PID)
	assert.Equal(t, "/workspace/process/cwd", sessions[0].CWD)
	assert.Equal(t, domainagent.ReadingNoSession, agyEvidence(sessions[0]).Reading)
}

func TestLiveSessions_OpenFileWithoutSummaryMetadataIsUnknown(t *testing.T) {
	session := agyLiveSession(t, agyOpenLine(
		220, agyConversationA, "1790346600 10", "", "", "", false, false, "", "",
	))

	assert.Equal(t, agyConversationA, session.SessionID)
	assert.Equal(t, "/workspace/process/cwd", session.CWD)
	assert.Equal(t, domainagent.ReadingUnrecognized, agyEvidence(session).Reading)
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
			session := agyLiveSession(t, agyOpenLine(
				220, agyConversationA, "1790346600 10", tt.status, "1790346600",
				"", tt.notFullyIdle, false, `["file:///workspace/user/project"]`, "",
			))

			assert.Equal(t, domainagent.ReadingBusy, agyEvidence(session).Reading)
			assert.Equal(t, agyConversationA, session.SessionID)
			assert.Equal(t, "/workspace/user/project", session.CWD)
			assert.Zero(t, session.StartedAt, "the collection does not know when the process started")
			assert.Equal(t, &ports.LogVersion{ModTime: 1790346600, Size: 10}, session.Log)
		})
	}
}

func TestLiveSessions_BusyFromTranscriptWork(t *testing.T) {
	for name, transcript := range map[string]string{
		"running transcript": agyTranscriptLine("GENERIC", "RUNNING", "2026-12-23T01:02:03Z"),
		"user input":         agyTranscriptLine("USER_INPUT", "DONE", "2026-12-23T01:02:03Z"),
		"tool call":          agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z", "run_command"),
	} {
		t.Run(name, func(t *testing.T) {
			session := agyLiveSession(t, agyOpenLine(
				220, agyConversationA, "1790346600 10", "", "1790346600",
				"", false, false, "", transcript,
			))

			evidence := agyEvidence(session)
			assert.Equal(t, domainagent.ReadingBusy, evidence.Reading)
			assert.Equal(t, int64(1797987723000), evidence.Since)
		})
	}
}

func TestLiveSessions_IdleFromSummaryTerminalTranscriptOrKilledRun(t *testing.T) {
	for name, tt := range map[string]struct {
		status     string
		transcript string
		killed     bool
	}{
		"idle summary":        {status: "CASCADE_RUN_STATUS_IDLE"},
		"planner answer":      {transcript: agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")},
		"system message end":  {transcript: agyTranscriptLine("SYSTEM_MESSAGE", "DONE", "2026-12-23T01:02:03Z")},
		"canceled":            {transcript: agyTranscriptLine("GENERIC", "CANCELED", "2026-12-23T01:02:03Z")},
		"canceled user input": {transcript: agyTranscriptLine("USER_INPUT", "CANCELED", "2026-12-23T01:02:03Z")},
		"error":               {transcript: agyTranscriptLine("GENERIC", "ERROR", "2026-12-23T01:02:03Z")},
		"error user input":    {transcript: agyTranscriptLine("USER_INPUT", "ERROR", "2026-12-23T01:02:03Z")},
		"killed":              {killed: true},
	} {
		t.Run(name, func(t *testing.T) {
			session := agyLiveSession(t, agyOpenLine(
				220, agyConversationA, "1790346600 10", tt.status, "1790346600",
				"", false, tt.killed, "", tt.transcript,
			))

			assert.Equal(t, domainagent.ReadingIdle, agyEvidence(session).Reading)
		})
	}
}

func TestLiveSessions_WaitingForAskQuestionUsesTheTranscriptTime(t *testing.T) {
	transcript := agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z", "ask_question")
	session := agyLiveSession(t, agyOpenLine(
		220, agyConversationA, "1790346600 10", "CASCADE_RUN_STATUS_RUNNING", "1790346600",
		"", false, false, "", transcript,
	))

	evidence := agyEvidence(session)
	assert.Equal(t, domainagent.ReadingWaiting, evidence.Reading)
	assert.Equal(t, "a question from Antigravity CLI", evidence.WaitingFor)
	assert.Equal(t, "ask_question", evidence.WaitKind)
	assert.Equal(t, int64(1797987723000), evidence.WaitStart)
	assert.Equal(t, int64(1797987723000), evidence.Since)

	agent := domainagent.Reduce(domainagent.Agent{}, domainagent.SessionObservation{
		Key: domainagent.Key{Host: "", Vendor: AgentID, SessionID: agyConversationA}, Evidence: session.Evidence,
	})
	assert.Equal(t, domainagent.StateWait, agent.State)
	assert.Equal(t, domainagent.WaitSignature(
		domainagent.Key{Host: "", Vendor: AgentID, SessionID: agyConversationA}, 1797987723000, "ask_question",
	), agent.WaitID)
}

func TestLiveSessions_CorruptOpenMetadataKeepsTheSessionUnknown(t *testing.T) {
	cases := map[string]string{
		"bool": agyOpenLine(220, agyConversationA, "1790346600 10", "", "1790346600", "", true, false, "", ""),
		"parent ID": agyOpenLine(
			220, agyConversationA, "1790346600 10", "", "1790346600", "not-a-uuid", false, false, "", "",
		),
		"stamp": agyOpenLine(220, agyConversationA, "not-a-stamp", "", "1790346600", "", false, false, "", ""),
	}
	for name, line := range cases {
		t.Run(name, func(t *testing.T) {
			if name == "bool" {
				line = strings.Replace(line, "	1	0	", "	maybe	0	", 1)
			}
			collected := &Collected{}
			collected.AddRow(agySectionOpen, line)
			sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))
			require.Len(t, sessions, 1)
			assert.Equal(t, agyConversationA, sessions[0].SessionID)
			assert.Equal(t, domainagent.ReadingUnrecognized, agyEvidence(sessions[0]).Reading)
		})
	}
}

func TestLiveSessions_AskQuestionWithoutATimeIsUnknown(t *testing.T) {
	session := agyLiveSession(t, agyOpenLine(
		220, agyConversationA, "1790346600 10", "", "1790346600",
		"", false, false, "", agyTranscriptLine("PLANNER_RESPONSE", "DONE", "not-a-time", "ask_question"),
	))

	assert.Equal(t, domainagent.ReadingUnrecognized, agyEvidence(session).Reading)
}

func TestLiveSessions_MalformedTranscriptIsUnknownEvenWhenSummaryIsIdle(t *testing.T) {
	session := agyLiveSession(t, agyOpenLine(
		220, agyConversationA, "1790346600 10", "CASCADE_RUN_STATUS_IDLE", "1790346600",
		"", false, false, "", `{"type":`,
	))

	assert.Equal(t, domainagent.ReadingUnrecognized, agyEvidence(session).Reading)
}

func TestLiveSessions_UnknownSummaryStatusIsUnknownEvenWhenAskQuestionWaits(t *testing.T) {
	session := agyLiveSession(t, agyOpenLine(
		220, agyConversationA, "1790346600 10", "CASCADE_RUN_STATUS_FUTURE", "1790346600",
		"", false, false, "", agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z", "ask_question"),
	))

	assert.Equal(t, domainagent.ReadingUnrecognized, agyEvidence(session).Reading)
}

func TestLiveSessions_MetadataArityCorruptionStaysAttachedUnknown(t *testing.T) {
	line := strings.Join([]string{"220", agyConversationA, "1790346600 10", "CASCADE_RUN_STATUS_IDLE"}, "\t")
	collected := &Collected{}
	collected.AddRow(agySectionOpen, line)
	collected.AddRow(agySectionConversations, agyStoppedLine(
		1790346600, agyConversationA, "1790346590 10", `["file:///workspace/user/project"]`,
	))
	prepared := collected.Prepared()
	sessions := prepared.LiveSessions(agyObservation(agyProcess(220)))

	require.Len(t, sessions, 1)
	assert.Equal(t, agyConversationA, sessions[0].SessionID)
	assert.Equal(t, domainagent.ReadingUnrecognized, agyEvidence(sessions[0]).Reading)
	assert.Empty(
		t, prepared.StoppedSessions(agyObservation(), sessions), "the malformed live row still claims the session",
	)
}

func TestLiveSessions_ChildConversationRowsDoNotBecomeTopLevelTasks(t *testing.T) {
	session := agyLiveSession(t, agyOpenLine(
		220, agyConversationC, "1790346600 10", "CASCADE_RUN_STATUS_IDLE", "1790346600",
		agyConversationA, false, false, "", "",
	))

	assert.Empty(t, session.SessionID)
	assert.Equal(t, domainagent.ReadingNoSession, agyEvidence(session).Reading)
}

func TestLiveSessions_DeduplicatesOpenFilesAndPrefersTheNewestTopLevelConversation(t *testing.T) {
	collected := &Collected{}
	collected.AddRow(agySectionOpen, agyOpenLine(
		220, agyConversationA, "1790346500 10", "CASCADE_RUN_STATUS_IDLE", "1790346500",
		"", false, false, "", "",
	))
	for i := 0; i < 2; i++ {
		collected.AddRow(agySectionOpen, agyOpenLine(
			220, agyConversationC, "1790346500 10", "CASCADE_RUN_STATUS_IDLE", "1790346500",
			agyConversationA, false, false, "", "",
		))
		collected.AddRow(agySectionOpen, agyOpenLine(
			220, agyConversationA, "1790346600 20", "CASCADE_RUN_STATUS_IDLE", "1790346600",
			"", false, false, "", "",
		))
	}
	sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))

	require.Len(t, sessions, 1)
	assert.Equal(t, agyConversationA, sessions[0].SessionID)
	assert.Equal(t, &ports.LogVersion{ModTime: 1790346600, Size: 20}, sessions[0].Log)
}

func TestLiveSessions_DistinctOpenConversationsAreAmbiguousNotNewest(t *testing.T) {
	collected := &Collected{}
	collected.AddRow(agySectionOpen, agyOpenLine(
		220, agyConversationA, "1790346500 10", "CASCADE_RUN_STATUS_IDLE", "1790346500",
		"", false, false, "", "",
	))
	collected.AddRow(agySectionOpen, agyOpenLine(
		220, agyConversationB, "1790346600 20", "CASCADE_RUN_STATUS_IDLE", "1790346600",
		"", false, false, "", "",
	))

	sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))
	require.Len(t, sessions, 1)
	assert.Empty(t, sessions[0].SessionID, "two conversations cannot tell which one the pane shows")
	assert.Equal(t, domainagent.ReadingUnrecognized, agyEvidence(sessions[0]).Reading)
	assert.Equal(t, "/workspace/process/cwd", sessions[0].CWD)
	agent := domainagent.Reduce(domainagent.Agent{}, domainagent.SessionObservation{
		Key: domainagent.Key{Host: "", Vendor: AgentID}, Evidence: sessions[0].Evidence,
	})
	assert.Equal(t, domainagent.StateUnknown, agent.State)
}

func TestStoppedSessions_WorkspaceJSONIsDataWithHostileCharacters(t *testing.T) {
	json := `["file:///workspace/user/with%20space","file:///workspace/user/ファイル",` +
		`"file:///workspace/user/escaped\/slash","file:///workspace/user/unicode\u0020space"]`
	collected := &Collected{}
	collected.AddRow(agySectionConversations, agyStoppedLine(1790346600, agyConversationA, "1790346590 10", json))

	stopped := collected.Prepared().StoppedSessions(agyObservation(), nil)
	require.Len(t, stopped, 1)
	assert.Equal(t, "/workspace/user/with space", stopped[0].CWD)
	assert.Equal(t, []string{
		"/workspace/user/with space", "/workspace/user/ファイル",
		"/workspace/user/escaped/slash", "/workspace/user/unicode space",
	}, agyWorkspacePaths(json))

	for name, hostile := range map[string]string{
		"quote":         `["file:///workspace/user/quote\"x"]`,
		"backslash":     `["file:///workspace/user/backslash\\x"]`,
		"newline":       `["file:///workspace/user/line\nbreak"]`,
		"tab":           `["file:///workspace/user/tab\tbreak"]`,
		"unicode angle": `["file:///workspace/user/\u003cangle\u003e"]`,
	} {
		assert.Empty(t, agyWorkspacePaths(hostile), name)
	}
}

func TestCollected_UnknownFormatsAreReportedAndStateIsUnrecognized(t *testing.T) {
	collected := &Collected{}
	collected.AddRow(agySectionOpen, agyOpenLine(
		220, agyConversationA, "1790346600 10", "CASCADE_RUN_STATUS_FUTURE", "1790346600",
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

func TestLiveSessions_InvalidTranscriptStatusIsUnrecognized(t *testing.T) {
	session := agyLiveSession(t, agyOpenLine(
		220, agyConversationA, "1790346600 10", "", "1790346600",
		"", false, false, "", agyTranscriptLine("GENERIC", "INVALID", "2026-12-23T01:02:03Z"),
	))

	assert.Equal(t, domainagent.ReadingUnrecognized, agyEvidence(session).Reading)
}

func TestStoppedSessions_ExcludeLiveAndDuplicateConversations(t *testing.T) {
	collected := &Collected{}
	collected.AddRow(agySectionConversations, agyStoppedLine(
		1790346600, agyConversationA, "1790346590 10", `["file:///workspace/user/live"]`,
	))
	collected.AddRow(agySectionConversations, agyStoppedLine(
		1790346500, agyConversationB, "1790346490 20",
		`["file:///workspace/user/with%20space","not-a-uri","file:///workspace/user/with%20space"]`,
	))
	collected.AddRow(agySectionConversations, agyStoppedLine(
		1790346500, agyConversationB, "1790346490 20", `["file:///workspace/user/duplicate"]`,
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
	assert.Nil(t, prepared.LogVersionFor(agyConversationC, nil))
}

func TestStoppedSessions_ExcludePanemuxSummaryTemporaryConversations(t *testing.T) {
	root := t.TempDir()
	realCache := filepath.Join(root, "real cache")
	linkCache := filepath.Join(root, "link cache")
	require.NoError(t, os.MkdirAll(realCache, 0o700))
	require.NoError(t, os.Symlink(realCache, linkCache))
	cachedir.SetForTest(t, linkCache)
	summaryPath := func(cache, digits string) string {
		return filepath.Join(cache, "panemux", "agy-summary", "panemux-agy-summary-"+digits, "cwd")
	}
	resolvedRealCache, err := filepath.EvalSymlinks(realCache)
	require.NoError(t, err)
	logical := "file://" + summaryPath(linkCache, "123456")
	physical := "file://" + summaryPath(resolvedRealCache, "987")
	mixedJSON, err := json.Marshal([]string{logical, "file:///workspace/user/project"})
	require.NoError(t, err)

	summaryA := "44444444-4444-4444-8444-444444444444"
	summaryB := "55555555-5555-4555-8555-555555555555"
	userTask := "66666666-6666-4666-8666-666666666666"
	lookalike := "77777777-7777-4777-8777-777777777777"
	mixed := "88888888-8888-4888-8888-888888888888"
	broken := "99999999-9999-4999-8999-999999999999"

	collected := Driver{}.NewCollection()
	for _, row := range [][2]string{
		{summaryA, `["` + logical + `"]`},
		{summaryB, `["` + physical + `"]`},
		{userTask, `["file:///workspace/user/project"]`},
		{lookalike, `["` + logical + `2"]`},
		{mixed, string(mixedJSON)},
		{broken, `["` + logical + `"`},
	} {
		collected.AddRow(agySectionConversations, agyStoppedLine(1790346600, row[0], "1790346590 8192", row[1]))
	}

	stopped := collected.Prepared().StoppedSessions(agyObservation(), nil)
	var ids []string
	cwds := map[string]string{}
	for _, session := range stopped {
		ids = append(ids, session.SessionID)
		cwds[session.SessionID] = session.CWD
	}
	assert.NotContains(t, ids, summaryA, "panemux's own summary run is not a stopped user task")
	assert.NotContains(t, ids, summaryB, "the symlink-resolved spelling of panemux's cache is the same location")
	assert.Contains(t, ids, userTask)
	assert.Contains(t, ids, lookalike, "only the exact cache temporary cwd shape is excluded")
	assert.Contains(t, ids, mixed, "a conversation with any user workspace is not panemux's empty summary run")
	assert.Contains(t, ids, broken, "broken workspace metadata keeps the existing unknown handling")
	assert.Empty(t, cwds[broken])
}

func TestStoppedSessions_SummaryShapedDirectoryOutsideCacheStaysVisible(t *testing.T) {
	cachedir.SetForTest(t, filepath.Join(t.TempDir(), "cache"))
	collected := Driver{}.NewCollection()
	collected.AddRow(agySectionConversations, agyStoppedLine(
		1790346600, agyConversationA, "1790346590 8192",
		`["file:///tmp/panemux-agy-summary-123456/cwd"]`,
	))

	stopped := collected.Prepared().StoppedSessions(agyObservation(), nil)
	require.Len(t, stopped, 1)
	assert.Equal(t, agyConversationA, stopped[0].SessionID,
		"fix3 limits the exclusion to panemux's actual cache location; a hand-run lookalike elsewhere stays visible")
}

func TestStoppedSessions_ExactSummaryCacheLocationIgnoresThePaneAllowlist(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "cache 日本@~+';$`x`")
	summaryPath := filepath.Join(cache, "panemux", "agy-summary", "panemux-agy-summary-123456", "cwd")
	workspaceJSON, err := json.Marshal([]string{"file://" + summaryPath})
	require.NoError(t, err)
	locations := []string{filepath.Join(cache, "panemux", "agy-summary")}

	assert.True(t, agySummaryWorkspaceOnly(string(workspaceJSON), locations))
	outsideExactCache := `["file:///workspace/a;b/panemux/agy-summary/panemux-agy-summary-123/cwd"]`
	assert.False(t, agySummaryWorkspaceOnly(outsideExactCache, locations),
		"the exact-cache judgment does not widen the same shape elsewhere")

	cachedir.SetForTest(t, cache)
	collected := Driver{}.NewCollection()
	collected.AddRow(agySectionConversations,
		agyStoppedLine(1790346600, agyConversationA, "1790346590 8192", string(workspaceJSON)))
	assert.Empty(t, collected.Prepared().StoppedSessions(agyObservation(), nil))
}

func TestStoppedSessions_SummaryWorkspacePathShape(t *testing.T) {
	locations := []string{"/cache/panemux/agy-summary", "/private/cache/panemux/agy-summary"}
	for _, workspaceJSON := range []string{
		`["file:///cache/panemux/agy-summary/panemux-agy-summary-1/cwd"]`,
		`["file://localhost/private/cache/panemux/agy-summary/panemux-agy-summary-123/cwd/"]`,
		`["file:///cache//panemux/agy-summary/panemux-agy-summary-123/./cwd"]`,
		`["file:///cache/panemux/agy-summary/panemux-agy-summary-123/%63%77%64"]`,
		`["file:///cache/panemux/agy-summary/panemux-agy-summary-123/cwd",` +
			`"file:///private/cache/panemux/agy-summary/panemux-agy-summary-456/cwd"]`,
	} {
		assert.True(t, agySummaryWorkspaceOnly(workspaceJSON, locations), workspaceJSON)
	}
	for _, workspaceJSON := range []string{
		``,
		`[]`,
		`["file:///cache/panemux-agy-summary-123/cwd"]`,
		`["file:///other/panemux/agy-summary/panemux-agy-summary-123/cwd"]`,
		`["file:///cache/panemux/agy-summary/panemux-agy-summary-123"]`,
		`["file:///cache/panemux/agy-summary/panemux-agy-summary-123/cwd2"]`,
		`["file:///cache/panemux/agy-summary/panemux-agy-summary-/cwd"]`,
		`["file:///cache/panemux/agy-summary/panemux-agy-summary-abc/cwd"]`,
		`["file:///cache/panemux/agy-summary/x-panemux-agy-summary-123/cwd"]`,
		`["file:///workspace/a;b/panemux/agy-summary/panemux-agy-summary-123/cwd"]`,
		`["file:///cache/panemux/agy-summary/panemux-agy-summary-123/%zz/cwd"]`,
		`["https://example.invalid/cache/panemux/agy-summary/panemux-agy-summary-123/cwd"]`,
		`["file:///cache/panemux/agy-summary/panemux-agy-summary-123/cwd?x=1"]`,
		`["file:///cache/panemux/agy-summary/panemux-agy-summary-123/cwd#x"]`,
		`["file://user@localhost/cache/panemux/agy-summary/panemux-agy-summary-123/cwd"]`,
		`["file:///cache/panemux/agy-summary/panemux-agy-summary-123/cwd",42]`,
		`not json`,
	} {
		assert.False(t, agySummaryWorkspaceOnly(workspaceJSON, locations), workspaceJSON)
	}
}

func TestStoppedSessions_PIDOnlyLiveSessionsClaimOneConversationInTheirDirectory(t *testing.T) {
	collected := &Collected{}
	collected.AddRow(agySectionConversations, agyStoppedLine(
		1790346500, agyConversationA, "1790346490 20", `["file:///workspace/user/project"]`,
	))
	collected.AddRow(agySectionConversations, agyStoppedLine(
		1790346400, agyConversationB, "1790346390 20", `["file:///workspace/user/project"]`,
	))

	starting := ports.Session{
		PID: 220, CWD: "/workspace/user/project",
		Evidence: []domainagent.Evidence{{Source: domainagent.SourceStateFile, Reading: domainagent.ReadingNoSession}},
	}
	stopped := collected.Prepared().StoppedSessions(agyObservation(), []ports.Session{starting})
	require.Len(t, stopped, 1)
	assert.Equal(t, agyConversationB, stopped[0].SessionID)
}

func TestStoppedSessions_AmbiguousLiveSessionsDoNotClaimAConversation(t *testing.T) {
	collected := &Collected{}
	for _, sessionID := range []string{agyConversationA, agyConversationB} {
		collected.AddRow(agySectionOpen, agyOpenLine(
			220, sessionID, "1790346600 10", "CASCADE_RUN_STATUS_IDLE", "1790346600",
			"", false, false, "", "",
		))
	}
	collected.AddRow(agySectionConversations, agyStoppedLine(
		1790346500, agyConversationA, "1790346490 20", `["file:///workspace/user/project"]`,
	))
	collected.AddRow(agySectionConversations, agyStoppedLine(
		1790346400, agyConversationC, "1790346390 20", `["file:///workspace/user/project"]`,
	))
	ambiguous := ports.Session{
		PID: 220, CWD: "/workspace/user/project",
		Evidence: []domainagent.Evidence{{Source: domainagent.SourceStateFile, Reading: domainagent.ReadingUnrecognized}},
	}

	stopped := collected.Prepared().StoppedSessions(agyObservation(), []ports.Session{ambiguous})
	require.Len(t, stopped, 1)
	assert.Equal(t, agyConversationC, stopped[0].SessionID, "the open conversations are not stopped or claimed")
}

func TestAgyCollectSections(t *testing.T) {
	sections := Driver{}.Sections()
	require.Len(t, sections, 2)

	open := sections[0]
	assert.Equal(t, agySectionOpen, open.Name)
	assert.Equal(t, ports.StageLive, open.Stage)
	assert.False(t, open.Files)
	assert.Contains(t, open.Script, `agy_state=/.gemini/antigravity-cli`)
	assert.Contains(t, open.Script, `"$agy_home$agy_state/presence":*.lock`)
	assert.Contains(t, open.Script, `"$agy_home$agy_state/conversations":*.db`)
	assert.Contains(t, open.Script, `$agy_home$agy_state/brain/$id/.system_generated/logs/transcript.jsonl`)
	assert.Contains(t, open.Script, `sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null | head -n 1`)
	assert.Contains(t, open.Script, `case $id in`)
	assert.Contains(t, open.Script, `parent_conversation_id`)
	assert.Contains(t, open.Script, `not_fully_idle`)
	assert.Contains(t, open.Script, `sql_guard`)
	assert.Contains(t, open.Script, `coalesce(workspace_uris, '')`)
	assert.Contains(t, open.Script, `meta="$tab$tab${tab}0${tab}0$tab"`)

	conversations := sections[1]
	assert.Equal(t, agySectionConversations, conversations.Name)
	assert.Equal(t, ports.StageStopped, conversations.Stage)
	assert.False(t, conversations.Files)
	assert.Contains(t, conversations.Script, `parent_conversation_id = ''`)
	assert.Contains(t, conversations.Script, `strftime('%s', 'now') - 604800`)
	assert.Contains(t, conversations.Script, `ORDER BY CAST(strftime('%s', last_modified_time) AS INTEGER) DESC LIMIT 100`)
	assert.Contains(t, conversations.Script, `sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null`)
	assert.Contains(t, conversations.Script, `sql_json_guard`)
	assert.Contains(t, conversations.Script, `agy_summary_shape_sql=`)
	assert.NotContains(t, conversations.Script, `{{`)

	assert.Equal(t, []string{"agy"}, Driver{}.ProcessHints())
	assert.Contains(t, Driver{}.StateNote(ports.StateNoteInput{State: domainagent.StateRun}), "no conversation")
	assert.Contains(t, Driver{}.StateNote(ports.StateNoteInput{State: domainagent.StateWait}), "question")
	assert.Contains(t, Driver{}.StateNote(ports.StateNoteInput{State: domainagent.StateUnknown}), "does not say")
	assert.Empty(t, Driver{}.StateNote(ports.StateNoteInput{State: domainagent.StateStop}))
}

func TestAgyShellQuoteAndSQLStringLiteral(t *testing.T) {
	assert.Equal(t, "'it'\\''s'", agyShellQuote("it's"))
	assert.Equal(t, "''", agyShellQuote(""))
	assert.Equal(t, "'it''s'", agySQLStringLiteral("it's"))
}

func TestAgySummaryURIPrefixesStayWithinTheGoExclusion(t *testing.T) {
	base := func(cache string) string { return filepath.Join(cache, "panemux", "agy-summary") }
	assert.Len(t, agySummaryURIPrefixes(base("/workspace/cache 日本@~+")), 4,
		"raw and standard percent-encoded spellings are accepted for empty and localhost authorities")
	assert.Len(t, agySummaryURIPrefixes(base("/workspace/cache%percent")), 2,
		"the raw percent spelling is not canonical, but the properly percent-encoded spelling is")
	quoteShape := agySummarySQLShape(base("/workspace/cache'quote"))
	assert.Len(t, agySummaryURIPrefixes(base("/workspace/cache'quote")), 4,
		"the exact cache location is hidden even when its characters are outside the pane allowlist")
	assert.Contains(t, quoteShape, "cache''quote", "SQL apostrophes are doubled")
	assert.Contains(t, quoteShape, "cache%27quote", "the standard percent-encoded spelling is present")
	assert.Equal(t, "0", agySummarySQLShape(""), "a base that cannot form a file URI still fails closed")
}

func TestRegisteredCollectionCapturesCacheSpellingsWhenSectionsAreComposed(t *testing.T) {
	cacheA := filepath.Join(t.TempDir(), "cache a")
	require.NoError(t, os.MkdirAll(cacheA, 0o700))
	cachedir.SetForTest(t, cacheA)
	registration := Registration()
	_ = registration.Collection.Sections()

	cacheB := filepath.Join(t.TempDir(), "cache b")
	require.NoError(t, os.MkdirAll(cacheB, 0o700))
	workspaceAt := func(cache, digits string) string {
		path := filepath.Join(cache, "panemux", "agy-summary", "panemux-agy-summary-"+digits, "cwd")
		data, err := json.Marshal([]string{"file://" + path})
		require.NoError(t, err)
		return string(data)
	}

	t.Run("a later cache substitution does not rewrite the composed collection", func(t *testing.T) {
		cachedir.SetForTest(t, cacheB)
		collected := registration.Collection.NewCollection()
		collected.AddRow(agySectionConversations,
			agyStoppedLine(1790346600, agyConversationA, "1790346590 8192", workspaceAt(cacheA, "123")))
		collected.AddRow(agySectionConversations,
			agyStoppedLine(1790346500, agyConversationB, "1790346490 8192", workspaceAt(cacheB, "456")))

		stopped := collected.Prepared().StoppedSessions(agyObservation(), nil)
		require.Len(t, stopped, 1)
		assert.Equal(t, agyConversationB, stopped[0].SessionID,
			"the collection keeps the cache location captured with its script rather than rereading the mutable test seam")
	})
}

func TestAgySummaryCacheSpellingsWithoutCache(t *testing.T) {
	cachedir.SetFailingForTest(t, assert.AnError)
	collected := Driver{}.NewCollection()
	workspaceJSON := `["file:///workspace/cache'quote/panemux/agy-summary/panemux-agy-summary-123/cwd"]`
	collected.AddRow(agySectionConversations,
		agyStoppedLine(1790346600, agyConversationA, "1790346590 8192", workspaceJSON))

	stopped := collected.Prepared().StoppedSessions(agyObservation(), nil)
	require.Len(t, stopped, 1)
	assert.Equal(t, agyConversationA, stopped[0].SessionID,
		"when panemux cannot resolve its cache, no exact-cache exception applies")
}

func TestResolveAgySummaryPath(t *testing.T) {
	root := t.TempDir()
	realCache := filepath.Join(root, "real cache")
	require.NoError(t, os.MkdirAll(filepath.Join(realCache, "panemux", "agy-summary"), 0o700))
	cacheLink := filepath.Join(root, "cache-link")
	require.NoError(t, os.Symlink(realCache, cacheLink))
	base := filepath.Join(cacheLink, "panemux", "agy-summary")
	resolvedCache, err := filepath.EvalSymlinks(realCache)
	require.NoError(t, err)
	want := filepath.Join(resolvedCache, "panemux", "agy-summary")
	assert.Equal(t, want, resolveAgySummaryPath(base), "an existing base resolves directly")

	missingLeafCache := filepath.Join(root, "missing leaf")
	require.NoError(t, os.MkdirAll(missingLeafCache, 0o700))
	missingLink := filepath.Join(root, "missing-link")
	require.NoError(t, os.Symlink(missingLeafCache, missingLink))
	resolvedMissingCache, err := filepath.EvalSymlinks(missingLeafCache)
	require.NoError(t, err)
	assert.Equal(t,
		filepath.Join(resolvedMissingCache, "panemux", "agy-summary"),
		resolveAgySummaryPath(filepath.Join(missingLink, "panemux", "agy-summary")),
		"a missing leaf resolves through the existing cache root")

	realParent := filepath.Join(root, "real parent")
	require.NoError(t, os.MkdirAll(realParent, 0o700))
	parentLink := filepath.Join(root, "parent-link")
	require.NoError(t, os.Symlink(realParent, parentLink))
	resolvedParent, err := filepath.EvalSymlinks(realParent)
	require.NoError(t, err)
	assert.Equal(t,
		filepath.Join(resolvedParent, "absent-cache", "panemux", "agy-summary"),
		resolveAgySummaryPath(filepath.Join(parentLink, "absent-cache", "panemux", "agy-summary")),
		"a cache root that does not exist yet still resolves through its symlinked parent")

	resolvedRoot, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	absent := filepath.Join(root, "absent", "panemux", "agy-summary")
	if resolvedAbsent := filepath.Join(resolvedRoot, "absent", "panemux", "agy-summary"); resolvedAbsent != absent {
		assert.Equal(t, resolvedAbsent, resolveAgySummaryPath(absent),
			"an uncreated cache still resolves every symlink in its existing ancestors")
	} else {
		assert.Empty(t, resolveAgySummaryPath(absent),
			"an uncreated cache with no symlinked ancestor adds no second spelling")
	}
	assert.Empty(t, resolveAgySummaryPath(filepath.Join("relative", "panemux", "agy-summary")))
}

func TestValidAgySummaryURIPrefix(t *testing.T) {
	want := "/workspace/cache/panemux/agy-summary/panemux-agy-summary-0/cwd"
	valid := "file:///workspace/cache/panemux/agy-summary/panemux-agy-summary-"
	assert.True(t, validAgySummaryURIPrefix(valid, want))
	for _, prefix := range []string{
		"https:///workspace/cache/panemux/agy-summary/panemux-agy-summary-",
		"file://evil/workspace/cache/panemux/agy-summary/panemux-agy-summary-",
		"file://user@localhost/workspace/cache/panemux/agy-summary/panemux-agy-summary-",
		"file:///workspace/cache/panemux/agy-summary/panemux-agy-summary-%zz",
		"file:///workspace/cache/panemux/agy-summary/panemux-agy-summary-?x=",
	} {
		assert.False(t, validAgySummaryURIPrefix(prefix, want), prefix)
	}
}

func TestAgyConversationsScriptWithoutCacheDisablesTheSummaryPrefilter(t *testing.T) {
	cachedir.SetFailingForTest(t, os.ErrPermission)
	script := agyConversationsScript()
	assert.Contains(t, script, "agy_summary_shape_sql='0'")
	assert.NotContains(t, script, "{{")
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
		"agent_name TEXT NOT NULL DEFAULT '', parent_conversation_id TEXT NOT NULL DEFAULT '', " +
		"nesting_depth INTEGER NOT NULL DEFAULT 0, " +
		"battle_id TEXT NOT NULL DEFAULT '', winning_conversation_id TEXT NOT NULL DEFAULT '', " +
		"not_fully_idle NUMERIC NOT NULL DEFAULT 0, " +
		"killed NUMERIC NOT NULL DEFAULT 0, last_user_input_time DATETIME NOT NULL, " +
		"last_user_input_step_index INTEGER NOT NULL DEFAULT -1, " +
		"app_data_dir TEXT NOT NULL DEFAULT '', raw_summary BLOB, group_id TEXT NOT NULL DEFAULT '');"
	insert := func(id, parent, status, workspaces string, modified int64) {
		sql += fmt.Sprintf("INSERT INTO conversation_summaries(conversation_id,last_modified_time,workspace_uris,status,"+
			"parent_conversation_id,nesting_depth,not_fully_idle,killed,last_user_input_time) VALUES "+
			"('%s',datetime(%d,'unixepoch'),'%s','%s','%s',0,0,0,datetime(%d,'unixepoch'));",
			id, modified, workspaces, status, parent, modified)
	}
	insert(agyConversationA, "", "CASCADE_RUN_STATUS_IDLE", `["file:///workspace/user/project"]`, now-30)
	insert(agyConversationB, "", "CASCADE_RUN_STATUS_IDLE", `["file:///workspace/user/stopped%20space"]`, now-60)
	insert(agyConversationC, agyConversationA, "CASCADE_RUN_STATUS_IDLE", `["file:///workspace/user/child"]`, now-20)
	insert(
		"44444444-4444-4444-8444-444444444444", "", "CASCADE_RUN_STATUS_IDLE",
		`["file:///workspace/user/stale"]`, now-800000,
	)
	out, err := exec.Command(sqlite, db, sql).CombinedOutput() //nolint:gosec // this test's own database
	require.NoError(t, err, string(out))
}

func lsofPrintablePath(path string) string {
	var out strings.Builder
	for _, b := range []byte(path) {
		switch {
		case b == '\\':
			out.WriteString(`\\`)
		case b < 32 || b == 127 || b >= 128:
			_, _ = fmt.Fprintf(&out, `\x%02x`, b)
		default:
			out.WriteByte(b)
		}
	}
	return out.String()
}

func agyOpenScriptFixture(t *testing.T, transcriptBody string) (script, db string) {
	t.Helper()
	realHome := filepath.Join(t.TempDir(), "home-ファイル-\back-[glob]*?")
	require.NoError(t, os.Mkdir(realHome, 0o700))
	home := filepath.Join(t.TempDir(), "home-link")
	require.NoError(t, os.Symlink(realHome, home))
	homedir.SetForTest(t, home)
	now := time.Now().Unix()
	createAgySummariesDB(t, home, now)
	writeAgyTranscript(t, home, agyConversationA, transcriptBody)

	bin := filepath.Join(t.TempDir(), "bin")
	require.NoError(t, os.MkdirAll(bin, 0o700))
	writeCommand := func(name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(body), 0o700)) //nolint:gosec // a test fixture
	}
	canonicalHome, err := filepath.EvalSymlinks(home)
	require.NoError(t, err)
	printableHome := lsofPrintablePath(canonicalHome)
	writeCommand("ps", "#!/bin/sh\nprintf '  220 agy\n'\n")
	writeCommand("uname", "#!/bin/sh\nprintf 'Darwin\n'\n")
	writeCommand("lsof", "#!/bin/sh\n"+
		"printf 'p220\n'\n"+
		"printf 'n%s/.gemini/antigravity-cli/presence/"+agyConversationA+".lock\n' '"+printableHome+"'\n"+
		"printf 'n%s/.gemini/antigravity-cli/other/"+agyConversationA+".lock\n' '"+printableHome+"'\n"+
		"printf 'n%s/.gemini/antigravity-cli/presence/nested/"+agyConversationB+".lock\n' '"+printableHome+"'\n"+
		"printf 'n/not-the-home/.gemini/antigravity-cli/conversations/"+agyConversationB+".db\n'\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	script = `uid=501
exe_value_safe() { printf '%s\n' "$1"; }
lsof_names_without_controls() { cat; }
if stat -c %Y / >/dev/null 2>&1; then
	mtime() { stat -c '%Y %s' "$1"; }
else
	mtime() { stat -f '%m %z' "$1"; }
fi
` + agyOpenScript
	return script, filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
}

func TestRunLocal_AgyOpenSectionFindsOnlyOwnHomeConversationFiles(t *testing.T) {
	script, _ := agyOpenScriptFixture(
		t, agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")+"\n",
	)

	out, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	lines := nonEmptyLines(string(out))
	require.Len(t, lines, 1)
	parts := strings.Split(lines[0], "\t")
	require.Len(t, parts, 10)
	assert.Equal(t, "220", parts[0])
	assert.Equal(t, agyConversationA, parts[1])
	assert.Equal(t, "CASCADE_RUN_STATUS_IDLE", parts[3])
	assert.Equal(t, `["file:///workspace/user/project"]`, parts[8])
	assert.Contains(t, parts[9], `"type":"PLANNER_RESPONSE"`)
}

func TestRunLocal_AgyOpenSectionKeepsValidJSONWhitespaceInWorkspace(t *testing.T) {
	script, db := agyOpenScriptFixture(
		t, agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")+"\n",
	)
	sqlite, err := exec.LookPath("sqlite3")
	require.NoError(t, err)
	update := "UPDATE conversation_summaries SET workspace_uris = " +
		"'[\"file:///workspace/user/main\",' || char(9) || char(10) || char(13) || " +
		"'\"file:///workspace/user/tabbed\"]' " +
		"WHERE conversation_id = '" + agyConversationA + "';"
	updateOut, err := exec.Command(sqlite, db, update).CombinedOutput() //nolint:gosec // this test's own database
	require.NoError(t, err, string(updateOut))

	out, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	lines := nonEmptyLines(string(out))
	require.Len(t, lines, 1, string(out))
	parts := strings.Split(lines[0], "\t")
	require.Len(t, parts, 10, lines[0])
	assert.Equal(t, `["file:///workspace/user/main","file:///workspace/user/tabbed"]`, parts[8])

	collected := &Collected{}
	collected.AddRow(agySectionOpen, lines[0])
	sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))
	require.Len(t, sessions, 1)
	assert.Equal(t, domainagent.ReadingIdle, agyEvidence(sessions[0]).Reading)
	assert.Equal(t, "/workspace/user/main", sessions[0].CWD)
	assert.Empty(t, collected.InspectFormats(agyObservation()).Observations)
}

func TestRunLocal_AgyOpenSectionMarksEveryDelimitedMetadataFieldInvalid(t *testing.T) {
	script, db := agyOpenScriptFixture(
		t, agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")+"\n",
	)
	sqlite, err := exec.LookPath("sqlite3")
	require.NoError(t, err)
	update := "UPDATE conversation_summaries SET " +
		"status = 'CASCADE_RUN_STATUS_RUNNING' || char(10) || 'trailing' || char(9) || 'tab', " +
		"parent_conversation_id = 'parent' || char(13) || 'x', " +
		"not_fully_idle = '1' || char(10) || 'x', " +
		"killed = '0' || char(9) || 'x', " +
		"workspace_uris = '[\"file:///workspace/user/project' || char(10) || 'x\"]' " +
		"WHERE conversation_id = '" + agyConversationA + "';"
	updateOut, err := exec.Command(sqlite, db, update).CombinedOutput() //nolint:gosec // this test's own database
	require.NoError(t, err, string(updateOut))

	out, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	lines := nonEmptyLines(string(out))
	require.Len(t, lines, 1, string(out))
	parts := strings.Split(lines[0], "\t")
	require.Len(t, parts, 10, lines[0])
	assert.Equal(t, agyConversationA, parts[1])
	for _, index := range []int{3, 5, 6, 7, 8} {
		assert.Equal(t, "__agy_invalid__", parts[index], "metadata field %d", index)
	}
	assert.NotEmpty(t, parts[4], "the valid modification time stays intact")

	collected := &Collected{}
	collected.AddRow(agySectionOpen, lines[0])
	sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))
	require.Len(t, sessions, 1)
	assert.Equal(t, agyConversationA, sessions[0].SessionID)
	assert.Equal(t, domainagent.ReadingUnrecognized, agyEvidence(sessions[0]).Reading)
}

func TestRunLocal_AgyOpenSectionDelimiterInStatusCannotBecomeAKnownStatus(t *testing.T) {
	for name, statusSQL := range map[string]string{
		"middle newline":   "'CASCADE_RUN_STATUS_RUNN' || char(10) || 'ING'",
		"trailing newline": "'CASCADE_RUN_STATUS_IDLE' || char(10)",
		"embedded tab":     "'CASCADE_RUN_STATUS_RUNN' || char(9) || 'ING'",
	} {
		t.Run(name, func(t *testing.T) {
			script, db := agyOpenScriptFixture(
				t, agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")+"\n",
			)
			sqlite, err := exec.LookPath("sqlite3")
			require.NoError(t, err)
			update := "UPDATE conversation_summaries SET status = " + statusSQL +
				" WHERE conversation_id = '" + agyConversationA + "';"
			updateOut, err := exec.Command(sqlite, db, update).CombinedOutput() //nolint:gosec // this test's own database
			require.NoError(t, err, string(updateOut))

			out, err := runLocal(context.Background(), script)
			require.NoError(t, err)
			lines := nonEmptyLines(string(out))
			require.Len(t, lines, 1, string(out))
			parts := strings.Split(lines[0], "\t")
			require.Len(t, parts, 10, lines[0])
			assert.Equal(t, "__agy_invalid__", parts[3])

			collected := &Collected{}
			collected.AddRow(agySectionOpen, lines[0])
			sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))
			require.Len(t, sessions, 1)
			assert.Equal(t, domainagent.ReadingUnrecognized, agyEvidence(sessions[0]).Reading)
			assert.Equal(t, []ports.FormatObservation{{
				Kind: ports.FormatMalformedRow, Example: "agy/open: malformed row",
			}}, collected.InspectFormats(agyObservation()).Observations)
		})
	}
}

func TestRunLocal_AgyOpenSectionMarksAnOverlongFinalTranscriptRecord(t *testing.T) {
	for _, tt := range []struct {
		name string
		size int
	}{
		{name: "over the line limit", size: 70000},
		{name: "over the tail window", size: 1100000},
	} {
		t.Run(tt.name, func(t *testing.T) {
			payload := strings.Repeat("x", tt.size)
			transcript := `{"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-23T01:02:03Z",` +
				`"tool_calls":[{"name":"ask_question","args":{"question":"` + payload + `"}}]}` + "\n"
			script, _ := agyOpenScriptFixture(t, transcript)

			out, err := runLocal(context.Background(), script)
			require.NoError(t, err)
			lines := nonEmptyLines(string(out))
			require.Len(t, lines, 1, string(out))
			parts := strings.Split(lines[0], "\t")
			require.Len(t, parts, 10, lines[0])
			assert.Equal(t, agyTranscriptTruncated, parts[9])

			collected := &Collected{}
			collected.AddRow(agySectionOpen, lines[0])
			sessions := collected.Prepared().LiveSessions(agyObservation(agyProcess(220)))
			require.Len(t, sessions, 1)
			assert.Equal(t, domainagent.ReadingUnrecognized, agyEvidence(sessions[0]).Reading)
			assert.Equal(t, []ports.FormatObservation{{
				Kind: ports.FormatMalformedRow, Example: "agy/open transcript: over 64 KiB",
			}}, collected.InspectFormats(agyObservation()).Observations)
		})
	}
}

func TestRunLocal_AgyConversationsSectionReadsTheSummaryDatabase(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	now := time.Now().Unix()
	createAgySummariesDB(t, home, now)
	writeAgyTranscript(
		t, home, agyConversationA,
		agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")+"\n",
	)
	writeAgyTranscript(
		t, home, agyConversationB,
		agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")+"\n",
	)

	script := `if stat -c %Y / >/dev/null 2>&1; then
	mtime() { stat -c '%Y %s' "$1"; }
else
	mtime() { stat -f '%m %z' "$1"; }
fi
` + agyConversationsScriptForTest(t)
	out, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	lines := nonEmptyLines(string(out))
	require.Len(t, lines, 2)
	assert.Contains(t, lines[0], agyConversationA)
	assert.Contains(t, lines[1], agyConversationB)
	assert.NotContains(t, string(out), agyConversationC, "child conversations are not top-level tasks")
	assert.NotContains(t, string(out), "44444444-4444-4444-8444-444444444444", "the window is seven days")
	for _, line := range lines {
		assert.Len(t, strings.SplitN(line, "\t", 4), 4)
	}
}

func TestRunLocal_AgyConversationsSectionCountsTheLimitAfterSummaryExclusion(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	cache := filepath.Join(t.TempDir(), "cache")
	cachedir.SetForTest(t, cache)
	now := time.Now().Unix()
	createAgySummariesDB(t, home, now)
	db := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
	summaryPath := filepath.Join(cache, "panemux", "agy-summary", "panemux-agy-summary-123456", "cwd")
	workspaceJSON, err := json.Marshal([]string{"file://" + summaryPath})
	require.NoError(t, err)
	insertAgyWorkspaceRows(t, db, agySummaryCapRows(string(workspaceJSON), now))

	script := `if stat -c %Y / >/dev/null 2>&1; then
mtime() { stat -c '%Y %s' "$1"; }
else
mtime() { stat -f '%m %z' "$1"; }
fi
` + agyConversationsScriptForTest(t)
	out, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	assert.Contains(t, string(out), agyConversationA, "newer summary-only rows must not push user tasks out")
	assert.Contains(t, string(out), agyConversationB, "newer summary-only rows must not push user tasks out")
	assert.NotContains(t, string(out), "55555555-5555-4555-8555-", "summary-only rows are excluded before the cap")
	assert.Len(t, nonEmptyLines(string(out)), 2)
}

type agyWorkspaceInsert struct {
	id, workspaces string
	modified       int64
}

func insertAgyWorkspaceRows(t *testing.T, db string, rows []agyWorkspaceInsert) {
	t.Helper()
	sqlite, err := exec.LookPath("sqlite3")
	require.NoError(t, err)
	var inserts strings.Builder
	for _, row := range rows {
		workspaceSQL := strings.ReplaceAll(row.workspaces, "'", "''")
		fmt.Fprintf(&inserts, "INSERT INTO conversation_summaries"+
			"(conversation_id,last_modified_time,workspace_uris,status,parent_conversation_id,nesting_depth,"+
			"not_fully_idle,killed,last_user_input_time) VALUES "+
			"('%s',datetime(%d,'unixepoch'),'%s','CASCADE_RUN_STATUS_IDLE','',0,0,0,datetime(%d,'unixepoch'));",
			row.id, row.modified, workspaceSQL, row.modified)
	}
	insertCmd := exec.Command(sqlite, db, inserts.String()) //nolint:gosec // test database
	insertOut, err := insertCmd.CombinedOutput()
	require.NoError(t, err, string(insertOut))
}

func agySummaryCapRows(workspaceJSON string, now int64) []agyWorkspaceInsert {
	rows := make([]agyWorkspaceInsert, 0, 100)
	for i := 0; i < 100; i++ {
		rows = append(rows, agyWorkspaceInsert{
			id:         fmt.Sprintf("55555555-5555-4555-8555-%012d", i),
			workspaces: workspaceJSON,
			modified:   now + 100 + int64(i),
		})
	}
	return rows
}

func agyConversationsScriptForTest(t *testing.T) string {
	t.Helper()
	sections := Driver{}.Sections()
	require.Len(t, sections, 2)
	return sections[1].Script
}

func TestRunLocal_AgyConversationsSectionSummaryPrefilterUsesCacheLocationSpellings(t *testing.T) {
	names := []string{"raw", "percent encoded", "localhost raw", "localhost percent encoded"}
	uris := []func(path string) string{
		func(path string) string { return "file://" + path },
		func(path string) string { return (&url.URL{Scheme: "file", Path: path}).String() },
		func(path string) string { return "file://localhost" + path },
		func(path string) string {
			return strings.Replace((&url.URL{Scheme: "file", Path: path}).String(), "file://", "file://localhost", 1)
		},
	}
	for i, name := range names {
		uri := uris[i]
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			homedir.SetForTest(t, home)
			cache := filepath.Join(t.TempDir(), "cache 日本@~+")
			cachedir.SetForTest(t, cache)
			now := time.Now().Unix()
			createAgySummariesDB(t, home, now)
			db := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
			summaryPath := filepath.Join(cache, "panemux", "agy-summary", "panemux-agy-summary-123456", "cwd")
			workspaceJSON, err := json.Marshal([]string{uri(summaryPath)})
			require.NoError(t, err)
			insertAgyWorkspaceRows(t, db, agySummaryCapRows(string(workspaceJSON), now))

			script := `if stat -c %Y / >/dev/null 2>&1; then
mtime() { stat -c '%Y %s' "$1"; }
else
mtime() { stat -f '%m %z' "$1"; }
fi
` + agyConversationsScriptForTest(t)
			out, err := runLocal(context.Background(), script)
			require.NoError(t, err)
			assert.Contains(t, string(out), agyConversationA,
				"summary rows in panemux's cache location must not evict user tasks")
			assert.Contains(t, string(out), agyConversationB,
				"summary rows in panemux's cache location must not evict user tasks")
			assert.NotContains(t, string(out), "55555555-5555-4555-8555-", "summary rows are excluded before the cap")
			assert.Len(t, nonEmptyLines(string(out)), 2)
		})
	}
}

func TestRunLocal_AgyConversationsSectionSummaryPrefilterIncludesResolvedCacheSpelling(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	root := t.TempDir()
	realCache := filepath.Join(root, "real cache 日本@~+")
	require.NoError(t, os.MkdirAll(realCache, 0o700))
	cacheLink := filepath.Join(root, "cache-link")
	require.NoError(t, os.Symlink(realCache, cacheLink))
	cachedir.SetForTest(t, cacheLink)
	now := time.Now().Unix()
	createAgySummariesDB(t, home, now)
	db := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
	resolvedCache, err := filepath.EvalSymlinks(realCache)
	require.NoError(t, err)
	summaryPath := filepath.Join(resolvedCache, "panemux", "agy-summary", "panemux-agy-summary-123456", "cwd")
	workspaceJSON, err := json.Marshal([]string{"file://" + summaryPath})
	require.NoError(t, err)
	insertAgyWorkspaceRows(t, db, agySummaryCapRows(string(workspaceJSON), now))

	script := `if stat -c %Y / >/dev/null 2>&1; then
mtime() { stat -c '%Y %s' "$1"; }
else
mtime() { stat -f '%m %z' "$1"; }
fi
` + agyConversationsScriptForTest(t)
	out, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	assert.Contains(t, string(out), agyConversationA)
	assert.Contains(t, string(out), agyConversationB)
	assert.NotContains(t, string(out), "55555555-5555-4555-8555-")
}

func TestRunLocal_AgyConversationsSectionSummaryPrefilterMatchesCacheSpecialCharacters(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	cache := filepath.Join(t.TempDir(), "cache 日本@~+';$`x`")
	cachedir.SetForTest(t, cache)
	now := time.Now().Unix()
	createAgySummariesDB(t, home, now)
	db := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
	summaryPath := filepath.Join(cache, "panemux", "agy-summary", "panemux-agy-summary-123456", "cwd")
	workspaceJSON, err := json.Marshal([]string{"file://" + summaryPath})
	require.NoError(t, err)
	insertAgyWorkspaceRows(t, db, agySummaryCapRows(string(workspaceJSON), now))

	script := `if stat -c %Y / >/dev/null 2>&1; then
mtime() { stat -c '%Y %s' "$1"; }
else
mtime() { stat -f '%m %z' "$1"; }
fi
` + agyConversationsScriptForTest(t)
	out, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	assert.Contains(t, string(out), agyConversationA)
	assert.Contains(t, string(out), agyConversationB)
	assert.NotContains(t, string(out), "55555555-5555-4555-8555-")
}

func TestRunLocal_AgyConversationsSectionSummaryPrefilterKeepsMixedAndMalformedVisible(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	cache := filepath.Join(t.TempDir(), "cache")
	cachedir.SetForTest(t, cache)
	now := time.Now().Unix()
	createAgySummariesDB(t, home, now)
	db := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
	summaryPath := func(random string) string {
		return filepath.Join(cache, "panemux", "agy-summary", "panemux-agy-summary-"+random, "cwd")
	}
	twoSummaryWorkspaces := `["file://` + summaryPath("123") + `",` +
		`"file://localhost` + summaryPath("456") + `"]`
	mixedWorkspaces := `["file://` + summaryPath("123") + `",` +
		`"file:///workspace/user/project"]`
	nearMiss := func(random, leaf string) string {
		return `["file://` + filepath.Join(cache, "panemux", "agy-summary", "panemux-agy-summary-"+random, leaf) + `"]`
	}
	rows := []agyWorkspaceInsert{
		{id: "55555555-5555-4555-8555-555555555551", workspaces: twoSummaryWorkspaces},
		{id: "55555555-5555-4555-8555-555555555552", workspaces: mixedWorkspaces},
		{id: "55555555-5555-4555-8555-555555555561", workspaces: nearMiss("", "cwd")},
		{id: "55555555-5555-4555-8555-555555555562", workspaces: nearMiss("123x", "cwd")},
		{id: "55555555-5555-4555-8555-555555555563", workspaces: nearMiss("123", "xcwd")},
		{id: "55555555-5555-4555-8555-555555555564", workspaces: nearMiss("123", "cwd/extra")},
		{id: "55555555-5555-4555-8555-555555555553", workspaces: `not json`},
		{id: "55555555-5555-4555-8555-555555555554", workspaces: `[42]`},
		{id: "55555555-5555-4555-8555-555555555555", workspaces: `{"workspace":"file:///tmp/panemux-agy-summary-123/cwd"}`},
		{id: "55555555-5555-4555-8555-555555555556", workspaces: `["file:///tmp/panemux-agy-summary-123/%63%77%64"]`},
		{id: "55555555-5555-4555-8555-555555555557", workspaces: `["file:///tmp/panemux-agy-summary-123/cwd?x=1"]`},
		{id: "55555555-5555-4555-8555-555555555558", workspaces: `["file:///workspace/a;b/panemux-agy-summary-123/cwd"]`},
		{id: "55555555-5555-4555-8555-555555555559", workspaces: `["file:///workspace/a%3Bb/panemux-agy-summary-123/cwd"]`},
		{id: "55555555-5555-4555-8555-55555555555a", workspaces: `["file:///workspace/%zz/panemux-agy-summary-123/cwd"]`},
	}
	for i := range rows {
		rows[i].modified = now + 100 + int64(i)
	}
	insertAgyWorkspaceRows(t, db, rows)

	script := `if stat -c %Y / >/dev/null 2>&1; then
mtime() { stat -c '%Y %s' "$1"; }
else
mtime() { stat -f '%m %z' "$1"; }
fi
` + agyConversationsScriptForTest(t)
	out, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	assert.NotContains(t, string(out), "55555555-5555-4555-8555-555555555551",
		"every canonical workspace is a summary cwd")
	for _, id := range agyPrefilterVisibleIDs() {
		assert.Contains(t, string(out), id, "mixed, malformed, and non-canonical metadata fail visible")
	}
}

func agyPrefilterVisibleIDs() []string {
	return []string{
		"55555555-5555-4555-8555-555555555552",
		"55555555-5555-4555-8555-555555555561",
		"55555555-5555-4555-8555-555555555562",
		"55555555-5555-4555-8555-555555555563",
		"55555555-5555-4555-8555-555555555564",
		"55555555-5555-4555-8555-555555555553",
		"55555555-5555-4555-8555-555555555554",
		"55555555-5555-4555-8555-555555555555",
		"55555555-5555-4555-8555-555555555556",
		"55555555-5555-4555-8555-555555555557",
		"55555555-5555-4555-8555-555555555558",
		"55555555-5555-4555-8555-555555555559",
		"55555555-5555-4555-8555-55555555555a",
	}
}

func TestRunLocal_AgyConversationsSectionKeepsJSONWhitespaceInOneField(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	now := time.Now().Unix()
	createAgySummariesDB(t, home, now)
	writeAgyTranscript(
		t, home, agyConversationB,
		agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")+"\n",
	)
	sqlite, err := exec.LookPath("sqlite3")
	require.NoError(t, err)
	db := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
	out, err := exec.Command(sqlite, db, //nolint:gosec // this test's own database
		"UPDATE conversation_summaries SET workspace_uris = "+
			"'[\"file:///workspace/user/main\",' || char(9) || char(10) || char(13) || "+
			"'\"file:///workspace/user/tabbed\"]' "+
			"WHERE conversation_id = '"+agyConversationB+"';",
	).CombinedOutput()
	require.NoError(t, err, string(out))

	script := `if stat -c %Y / >/dev/null 2>&1; then
	mtime() { stat -c '%Y %s' "$1"; }
else
	mtime() { stat -f '%m %z' "$1"; }
fi
` + agyConversationsScriptForTest(t)
	scriptOut, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	var row string
	for _, line := range nonEmptyLines(string(scriptOut)) {
		if strings.Contains(line, agyConversationB) {
			row = line
		}
	}
	require.NotEmpty(t, row, string(scriptOut))
	parts := strings.Split(row, "\t")
	require.Len(t, parts, 4)
	assert.Equal(t, `["file:///workspace/user/main","file:///workspace/user/tabbed"]`, parts[3])

	collected := &Collected{}
	collected.AddRow(agySectionConversations, row)
	require.Len(t, collected.Conversations, 1)
	assert.Equal(t, "/workspace/user/main", firstAgyWorkspace(collected.Conversations[0].WorkspaceURIs))
}

func TestRunLocal_AgyConversationsSectionDoesNotJoinCorruptWorkspaceJSON(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	now := time.Now().Unix()
	createAgySummariesDB(t, home, now)
	writeAgyTranscript(
		t, home, agyConversationB,
		agyTranscriptLine("PLANNER_RESPONSE", "DONE", "2026-12-23T01:02:03Z")+"\n",
	)
	sqlite, err := exec.LookPath("sqlite3")
	require.NoError(t, err)
	db := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
	out, err := exec.Command(sqlite, db, //nolint:gosec // this test's own database
		"UPDATE conversation_summaries SET workspace_uris = "+
			"'[\"file:///workspace/user/pro' || char(10) || 'ject\"]' "+
			"WHERE conversation_id = '"+agyConversationB+"';",
	).CombinedOutput()
	require.NoError(t, err, string(out))

	script := `if stat -c %Y / >/dev/null 2>&1; then
	mtime() { stat -c '%Y %s' "$1"; }
else
	mtime() { stat -f '%m %z' "$1"; }
fi
` + agyConversationsScriptForTest(t)
	scriptOut, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	var row string
	for _, line := range nonEmptyLines(string(scriptOut)) {
		if strings.Contains(line, agyConversationB) {
			row = line
		}
	}
	require.NotEmpty(t, row, string(scriptOut))
	parts := strings.Split(row, "\t")
	require.Len(t, parts, 4)
	assert.Equal(t, "__agy_invalid__", parts[3])

	collected := &Collected{}
	collected.AddRow(agySectionConversations, row)
	require.Len(t, collected.Conversations, 1)
	assert.Empty(t, collected.Conversations[0].WorkspaceURIs)
	stopped := collected.Prepared().StoppedSessions(agyObservation(), nil)
	require.Len(t, stopped, 1)
	assert.Equal(t, agyConversationB, stopped[0].SessionID)
	assert.Empty(t, stopped[0].CWD)
	assert.Equal(t, []ports.FormatObservation{{
		Kind: ports.FormatMalformedRow, Example: "agy/conversations: malformed row",
	}}, collected.InspectFormats(agyObservation()).Observations)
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

func runLocal(ctx context.Context, script string) ([]byte, error) {
	home, err := homedir.Dir()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "sh", "-s", "--")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = append(os.Environ(), "HOME="+home)
	return cmd.Output()
}
