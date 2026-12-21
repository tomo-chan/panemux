//go:build panemux_fixture_agent

package fixture

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

const (
	fixtureBusy    = "11111111-2222-4333-8444-555555555501"
	fixtureWaiting = "11111111-2222-4333-8444-555555555502"
	fixtureMystery = "11111111-2222-4333-8444-555555555503"
	fixtureGone    = "11111111-2222-4333-8444-555555555504"
	fixtureOneShot = "11111111-2222-4333-8444-555555555505"
)

func fixtureStateJSON(pid int, sessionID, status string) string {
	return fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":"/workspace/user/project","status":%q,`+
		`"waitingFor":"approve the plan","statusUpdatedAt":1790346600000}`, pid, sessionID, status)
}

func TestFixtureAgent_SectionsAndHints(t *testing.T) {
	sections := Driver{}.Sections()
	require.Len(t, sections, 2)
	assert.Equal(t, fixtureSectionState, sections[0].Name)
	assert.Equal(t, ports.StageLive, sections[0].Stage)
	assert.True(t, sections[0].Files)
	assert.Equal(t, fixtureSectionLogs, sections[1].Name)
	assert.Equal(t, ports.StageStopped, sections[1].Stage)
	assert.Equal(t, []string{AgentID}, Driver{}.ProcessHints())
}

func collectedFixture(t *testing.T) ports.AgentCollection {
	t.Helper()
	c := Driver{}.NewCollection()
	for _, file := range []struct {
		name string
		data string
	}{
		{"301.json", fixtureStateJSON(301, fixtureBusy, "busy")},
		{"302.json", fixtureStateJSON(302, fixtureWaiting, "waiting")},
		{"303.json", fixtureStateJSON(303, fixtureMystery, "mystery")},
		{"304.json", fixtureStateJSON(304, fixtureGone, "busy")},
		{"305.json", fixtureStateJSON(305, fixtureOneShot, "busy")},
		{"306.json", "not json"},
		{"307.json", `{"pid":307,"sessionId":"../x","status":"busy"}`},
	} {
		c.AddFile(fixtureSectionState, file.name, []byte(file.data))
	}
	for _, row := range []string{
		"1790346000\t2048\t" + fixtureBusy + ".log",
		"1790346500\t4096\t" + fixtureBusy + ".log",
		"1790340000\t17\tnot-a-session.log",
		"garbled",
	} {
		c.AddRow(fixtureSectionLogs, row)
	}
	return c.Prepared()
}

func fixtureObservation() ports.HostObservation {
	return ports.HostObservation{ProcessByPID: map[int]ports.Process{
		301: {PID: 301, Command: "panemux-fixture-agent --session-id=" + fixtureBusy},
		302: {PID: 302, Command: "/workspace/user/bin/panemux-fixture-agent"},
		303: {PID: 303, Command: "panemux-fixture-agent"},
		305: {PID: 305, Command: "panemux-fixture-agent --print"},
	}}
}

func TestFixtureAgent_CollectionReadsOnlyInteractiveSessions(t *testing.T) {
	sessions := collectedFixture(t).LiveSessions(fixtureObservation())
	require.Len(t, sessions, 3, "a gone or one-shot process, and a file the fake CLI never writes, are no session")

	byID := map[string]ports.Session{}
	for _, session := range sessions {
		byID[session.SessionID] = session
		assert.Equal(t, "/workspace/user/project", session.CWD)
	}
	require.Contains(t, byID, fixtureBusy)
	require.Contains(t, byID, fixtureWaiting)
	require.Contains(t, byID, fixtureMystery)
	assert.Equal(t, domainagent.ReadingBusy, byID[fixtureBusy].Evidence[1].Reading)
	assert.Equal(t, domainagent.ReadingWaiting, byID[fixtureWaiting].Evidence[1].Reading)
	assert.Equal(t, domainagent.ReadingUnrecognized, byID[fixtureMystery].Evidence[1].Reading)
	assert.Equal(t, "approve the plan", byID[fixtureWaiting].Evidence[1].WaitingFor)
}

func TestFixtureAgent_CollectionLogVersionsAndStoppedSessions(t *testing.T) {
	prepared := collectedFixture(t)
	assert.Equal(t, &ports.LogVersion{ModTime: 1790346500, Size: 4096}, prepared.LogVersionFor(fixtureBusy, nil))
	current := &ports.LogVersion{ModTime: 1790346600, Size: 4096}
	assert.Same(t, current, prepared.LogVersionFor(fixtureBusy, current))
	assert.Nil(t, prepared.LogVersionFor(fixtureGone, nil))
	assert.Nil(t, prepared.StoppedSessions(fixtureObservation(), nil))
}

func TestFixtureAgent_StateNote(t *testing.T) {
	assert.Equal(t, "The fixture agent reported a status the dashboard does not recognize.",
		Driver{}.StateNote(ports.StateNoteInput{State: domainagent.StateUnknown}))
	assert.Empty(t, Driver{}.StateNote(ports.StateNoteInput{State: domainagent.StateBusy}))
}
