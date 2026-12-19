package claude

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

func collectStateJSON(pid int, sessionID, status string) []byte {
	return []byte(fmt.Sprintf(
		`{"pid":%d,"sessionId":%q,"cwd":"/workspace/user/project","status":%q,`+
			`"waitingFor":"input","statusUpdatedAt":3000,"updatedAt":2000,"startedAt":1000}`,
		pid, sessionID, status))
}

func collectObservation(processes ...ports.Process) ports.HostObservation {
	obs := ports.HostObservation{
		ProcessCWDs:  map[int]string{},
		ProcessByPID: map[int]ports.Process{},
		Processes:    processes,
	}
	for _, process := range processes {
		obs.ProcessByPID[process.PID] = process
	}
	return obs
}

func TestParseTranscriptRow(t *testing.T) {
	for name, tc := range map[string]struct {
		line string
		want Transcript
		ok   bool
	}{
		"complete": {
			line: "1790346000\t5d0b91c2.jsonl\t\"cwd\":\"/workspace/user/project\"\t2048",
			want: Transcript{ModTime: 1790346000, SessionID: "5d0b91c2", CWD: "/workspace/user/project", Size: 2048},
			ok:   true,
		},
		"two fields": {
			line: "3\tonly-two-fields.jsonl",
			want: Transcript{ModTime: 3, SessionID: "only-two-fields"},
			ok:   true,
		},
		"quoted cwd": {
			line: "4\tquoted.jsonl\t\"cwd\":\"/a\\\"b\"",
			want: Transcript{ModTime: 4, SessionID: "quoted", CWD: `/a"b`},
			ok:   true,
		},
		"broken cwd": {
			line: "5\tbroken.jsonl\t\"cwd\":\"/unterminated",
			want: Transcript{ModTime: 5, SessionID: "broken"},
			ok:   true,
		},
		"bad size": {
			line: "6\tbad-size.jsonl\t\"cwd\":\"/s\"\tlots",
			want: Transcript{ModTime: 6, SessionID: "bad-size", CWD: "/s"},
			ok:   true,
		},
		"negative size": {
			line: "7\tnegative-size.jsonl\t\t-1",
			want: Transcript{ModTime: 7, SessionID: "negative-size"},
			ok:   true,
		},
		"no tab":           {line: "no tab at all"},
		"bad timestamp":    {line: "bad\tname.jsonl\t"},
		"wrong suffix":     {line: "1\tno-suffix\t"},
		"bad session id":   {line: "2\tbad id!.jsonl\t"},
		"empty session id": {line: "2\t.jsonl\t"},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := parseTranscriptRow(tc.line)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestCollectedLiveSessionsReadsStateFiles(t *testing.T) {
	for status, reading := range map[string]domainagent.Reading{
		"busy":    domainagent.ReadingBusy,
		"waiting": domainagent.ReadingWaiting,
		"idle":    domainagent.ReadingIdle,
		"new":     domainagent.ReadingUnrecognized,
	} {
		t.Run(status, func(t *testing.T) {
			collected := &Collected{StateFiles: []StateFile{{Name: "121.json", Data: collectStateJSON(121, "sess-a", status)}}}
			prepared := collected.Prepared().(*Collected)
			process := ports.Process{PID: 121, PPID: 1, Command: "claude"}
			sessions := prepared.LiveSessions(collectObservation(process))

			require.Len(t, sessions, 1)
			session := sessions[0]
			assert.Equal(t, "sess-a", session.SessionID)
			assert.Equal(t, "/workspace/user/project", session.CWD)
			assert.Equal(t, 121, session.PID)
			assert.Equal(t, int64(1000), session.StartedAt)
			require.Len(t, session.Evidence, 2)
			assert.Equal(t, domainagent.Evidence{
				Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning,
			}, session.Evidence[0])
			assert.Equal(t, domainagent.Evidence{
				Source: domainagent.SourceStateFile, Reading: reading, Since: 3000,
				WaitingFor: "input", WaitStart: 3000, WaitKind: "input",
			}, session.Evidence[1])
		})
	}
}

func TestCollectedLiveSessionsIgnoresLeftoverStateFiles(t *testing.T) {
	collected := &Collected{StateFiles: []StateFile{{Name: "121.json", Data: collectStateJSON(121, "sess-a", "busy")}}}
	prepared := collected.Prepared().(*Collected)

	assert.Empty(t, prepared.LiveSessions(collectObservation()), "the pid is gone")
	reused := ports.Process{PID: 121, PPID: 1, Command: "/usr/sbin/sshd -D"}
	assert.Empty(t, prepared.LiveSessions(collectObservation(reused)), "the pid belongs to something else")
}

func TestCollectedLiveSessionsIncludesAClaudeNoStateFileExplains(t *testing.T) {
	process := ports.Process{PID: 121, PPID: 1, Command: "claude"}
	obs := collectObservation(process)
	obs.ProcessCWDs[121] = "/workspace/user/project"

	sessions := (&Collected{}).Prepared().(*Collected).LiveSessions(obs)
	require.Len(t, sessions, 1)
	assert.Empty(t, sessions[0].SessionID)
	assert.Equal(t, 121, sessions[0].PID)
	assert.Equal(t, "/workspace/user/project", sessions[0].CWD)
	assert.Equal(t, []domainagent.Evidence{{
		Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning,
	}}, sessions[0].Evidence)
}

func TestCollectedStoppedSessions(t *testing.T) {
	collected := &Collected{Transcripts: []Transcript{
		{ModTime: 50, SessionID: "older", CWD: "/older"},
		{ModTime: 90, SessionID: "live", CWD: "/live"},
		{ModTime: 80, SessionID: "claimed", CWD: "/running"},
		{ModTime: 70, SessionID: "older"},
		{ModTime: 60, SessionID: "stopped", CWD: "/stopped"},
	}}
	live := []ports.Session{
		{SessionID: "live"},
		{PID: 121, CWD: "/running"},
	}

	stopped := collected.StoppedSessions(ports.HostObservation{}, live)
	require.Equal(t, []ports.StoppedSession{
		{SessionID: "older", ModTime: 70},
		{SessionID: "stopped", CWD: "/stopped", ModTime: 60},
	}, stopped, "a live session is not repeated, a pid-only live session claims one log in its directory, "+
		"and a duplicate uses its newest log")
}

func TestCollectedLogVersionForUsesTheNewestTranscript(t *testing.T) {
	collected := &Collected{Transcripts: []Transcript{
		{ModTime: 50, SessionID: "s", Size: 5},
		{ModTime: 90, SessionID: "s", Size: 9},
		{ModTime: 80, SessionID: "other", Size: 8},
	}}

	assert.Equal(t, &ports.LogVersion{ModTime: 90, Size: 9}, collected.LogVersionFor("s", nil))
	current := &ports.LogVersion{ModTime: 1, Size: 1}
	assert.Same(t, current, collected.LogVersionFor("missing", current))
	assert.Same(t, current, collected.LogVersionFor("", current))
}

func TestCollectedStateFileProblems(t *testing.T) {
	collected := &Collected{StateFiles: []StateFile{
		{Name: "odd.json", Data: []byte("{")},
		{Name: "6.json", Data: []byte("{")},
		{Name: "5.json", Data: []byte("{")},
	}}
	prepared := collected.Prepared().(*Collected)
	process := ports.Process{PID: 5, PPID: 1, Command: "claude"}

	problems := prepared.StateFileProblems(collectObservation(process))
	require.Equal(t, []ports.StateFileProblem{
		{Name: "5.json", Reason: ports.StateFileNotJSON, Detail: "unexpected end of JSON input", PID: 5},
		{Name: "odd.json", Reason: ports.StateFileNotJSON, Detail: "unexpected end of JSON input"},
	}, problems, "a leftover file of a process that is gone is not reported")
}

func TestCollectedInspectFormats(t *testing.T) {
	collected := &Collected{StateFiles: []StateFile{
		{Name: "5.json", Data: []byte(`{"pid":5,"sessionId":"s5","status":"busy","statusUpdatedAt":5000,"version":"2.1.0"}`)},
		{Name: "6.json", Data: []byte(`{"pid":6,"sessionId":"s6","status":"pondering",` +
			`"statusUpdatedAt":9000,"version":"2.2.0"}`)},
		{Name: "7.json", Data: []byte(`{"pid":7,"sessionId":"s7"}`)},
		{Name: "8.json", Data: []byte("{")},
		{Name: "9.json", Data: []byte("{")},
	}}
	prepared := collected.Prepared().(*Collected)
	obs := collectObservation(
		ports.Process{PID: 5, PPID: 1, Command: "claude"},
		ports.Process{PID: 6, PPID: 1, Command: "claude"},
		ports.Process{PID: 7, PPID: 1, Command: "claude"},
		ports.Process{PID: 8, PPID: 1, Command: "claude"},
	)

	facts := prepared.InspectFormats(obs)
	require.Equal(t, []ports.FormatObservation{
		{Kind: ports.FormatUnknownStatus, Example: `status "pondering"`},
		{Kind: ports.StateFileNotJSON, Example: "8.json: unexpected end of JSON input"},
	}, facts.Observations)
	assert.Equal(t, []ports.FormatVersion{
		{Version: "2.1.0", At: 5000},
		{Version: "2.2.0", At: 9000},
		{Version: ""},
	}, facts.Versions)
}
