package app

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

type pendingClock struct{ now time.Time }

func (c *pendingClock) Now() time.Time { return c.now }
func (c *pendingClock) advance(d time.Duration) {
	c.now = c.now.Add(d)
}

func pendingSnapshot(hosts []PendingLabelsHost, tasks ...domainagent.Placement) PendingLabelsSnapshot {
	return PendingLabelsSnapshot{Hosts: hosts, Tasks: tasks}
}

func firstInTmux(host, name, sessionID string) domainagent.Placement {
	return domainagent.Placement{
		Key:         domainagent.Key{Host: host, Vendor: "first", SessionID: sessionID},
		TmuxSession: name,
	}
}

type putLog struct {
	err  error
	puts []ports.TaskRecord
}

func (l *putLog) put(rec ports.TaskRecord) error {
	l.puts = append(l.puts, rec)
	return l.err
}

var okHosts = []PendingLabelsHost{{Name: "", Collected: true}, {Name: "build-box", Collected: true}}

// The labels a new codex task was started with are recorded under the
// session ID the first collection that finds codex's session in the task's
// tmux session reports, and only once.
func TestPendingLabels_RecordedOnceTheSessionAppears(t *testing.T) {
	c := &pendingClock{now: time.Unix(1000, 0)}
	p := NewPendingLabels(c.Now, nil)
	p.Add("build-box", "first", "task-0a1b2c3d", []string{"payment", "api"})
	log := &putLog{}

	// Still at a start-up screen: the process is there, the session is not.
	running := firstInTmux("build-box", "task-0a1b2c3d", "")
	p.Apply(pendingSnapshot(okHosts, running), log.put)
	assert.Empty(t, log.puts)

	c.advance(10 * time.Minute)
	p.Apply(pendingSnapshot(okHosts,
		firstInTmux("", "task-0a1b2c3d", "session-b"),       // same name, another host
		firstInTmux("build-box", "task-other", "session-b"), // another tmux session
		firstInTmux("build-box", "task-0a1b2c3d", "session-a"),
	), log.put)
	require.Equal(t, []ports.TaskRecord{
		{Host: "build-box", Agent: "first", SessionID: "session-a", Labels: []string{"payment", "api"}},
	}, log.puts)

	p.Apply(pendingSnapshot(okHosts, firstInTmux("build-box", "task-0a1b2c3d", "session-a")), log.put)
	assert.Len(t, log.puts, 1, "recorded once")
}

// A task of another agent in the tmux session is not the session the labels
// were meant for: it neither claims them nor keeps them waiting, so they are
// dropped once the grace has passed.
func TestPendingLabels_AnotherAgentNeitherClaimsNorHoldsThem(t *testing.T) {
	c := &pendingClock{now: time.Unix(1000, 0)}
	p := NewPendingLabels(c.Now, nil)
	p.Add("", "first", "task-0a1b2c3d", []string{"x"})
	log := &putLog{}
	claude := firstInTmux("", "task-0a1b2c3d", "session-c")
	claude.Key.Vendor = "second"
	p.Apply(pendingSnapshot(okHosts, claude), log.put)
	assert.Empty(t, log.puts)
	assert.Equal(t, 1, p.Len(), "kept while young")

	c.advance(domainagent.PendingLabelsGrace)
	p.Apply(pendingSnapshot(okHosts, claude), log.put)
	assert.Empty(t, log.puts)
	assert.Equal(t, 0, p.Len(), "another agent does not keep them waiting")
}

// The lifecycle is the agent's, not codex's: labels held for any agent are
// recorded under that agent, by that agent's session only.
func TestPendingLabels_RecordedUnderTheAgentTheyWereHeldFor(t *testing.T) {
	p := NewPendingLabels((&pendingClock{now: time.Unix(1000, 0)}).Now, nil)
	p.Add("build-box", "third", "task-0a1b2c3d", []string{"x"})
	log := &putLog{}
	codex := firstInTmux("build-box", "task-0a1b2c3d", "session-a")
	third := firstInTmux("build-box", "task-0a1b2c3d", "session-b")
	third.Key.Vendor = "third"
	p.Apply(pendingSnapshot(okHosts, codex, third), log.put)
	assert.Equal(t, []ports.TaskRecord{
		{Host: "build-box", Agent: "third", SessionID: "session-b", Labels: []string{"x"}},
	}, log.puts)
}

// Two sessions of the agent in the tmux session cannot tell which one the
// labels were meant for: none is given them, and they are dropped with a
// line in the log.
func TestPendingLabels_TwoSessionsOfTheAgentAreAmbiguous(t *testing.T) {
	var logged []string
	p := NewPendingLabels((&pendingClock{now: time.Unix(1000, 0)}).Now, func(format string, args ...any) {
		logged = append(logged, fmt.Sprintf(format, args...))
	})
	p.Add("", "first", "task-0a1b2c3d", []string{"x"})
	log := &putLog{}
	p.Apply(pendingSnapshot(okHosts,
		firstInTmux("", "task-0a1b2c3d", "session-a"),
		firstInTmux("", "task-0a1b2c3d", "session-b"),
		firstInTmux("", "task-0a1b2c3d", "session-a"), // the same session twice is one
	), log.put)
	assert.Empty(t, log.puts)
	assert.Equal(t, 0, p.Len())
	require.Len(t, logged, 1)
	assert.Contains(t, logged[0], "task-0a1b2c3d")
	assert.Contains(t, logged[0], "2 first sessions")
}

func TestNewPendingLabels_LogsNothingWithoutALogger(t *testing.T) {
	p := NewPendingLabels(nil, nil)
	p.Add("", "first", "task-a", []string{"x"})
	p.Apply(pendingSnapshot(okHosts, firstInTmux("", "task-a", "session-a"), firstInTmux("", "task-a", "session-b")),
		(&putLog{}).put)
	assert.Equal(t, 0, p.Len(), "dropped as ambiguous")
}

// A session of the agent with an ID beside one still without an ID cannot
// tell which one the labels were meant for yet: they wait for the other.
func TestPendingLabels_WaitWhileASessionOfTheAgentHasNoIDYet(t *testing.T) {
	c := &pendingClock{now: time.Unix(1000, 0)}
	p := NewPendingLabels(c.Now, nil)
	p.Add("", "first", "task-0a1b2c3d", []string{"x"})
	log := &putLog{}
	starting := firstInTmux("", "task-0a1b2c3d", "")
	c.advance(10 * time.Minute)
	p.Apply(pendingSnapshot(okHosts, firstInTmux("", "task-0a1b2c3d", "session-a"), starting), log.put)
	assert.Empty(t, log.puts)
	assert.Equal(t, 1, p.Len(), "kept while a session of the agent has no ID yet")
}

// The same session ID on another host is another session.
func TestPendingLabels_TheSameSessionIDOnAnotherHostIsAnotherSession(t *testing.T) {
	p := NewPendingLabels((&pendingClock{now: time.Unix(1000, 0)}).Now, nil)
	p.Add("build-box", "first", "task-0a1b2c3d", []string{"x"})
	log := &putLog{}
	p.Apply(pendingSnapshot(okHosts, firstInTmux("", "task-0a1b2c3d", "session-a")), log.put)
	assert.Empty(t, log.puts)
	assert.Equal(t, 1, p.Len())
}

// One tmux session name can be held for two agents on one host, and each
// waits for its own.
func TestPendingLabels_KeyedByAgentToo(t *testing.T) {
	p := NewPendingLabels((&pendingClock{now: time.Unix(1000, 0)}).Now, nil)
	p.Add("", "first", "task-0a1b2c3d", []string{"x"})
	p.Add("", "second", "task-0a1b2c3d", []string{"y"})
	assert.Equal(t, 2, p.Len())
}

func TestPendingLabels_AFailedWriteIsRetried(t *testing.T) {
	p := NewPendingLabels((&pendingClock{now: time.Unix(1000, 0)}).Now, nil)
	p.Add("", "first", "task-0a1b2c3d", []string{"x"})
	log := &putLog{err: errors.New("disk full")}
	snap := pendingSnapshot(okHosts, firstInTmux("", "task-0a1b2c3d", "session-a"))
	p.Apply(snap, log.put)
	log.err = nil
	p.Apply(snap, log.put)
	p.Apply(snap, log.put)
	assert.Len(t, log.puts, 2, "retried after the failure, then done")
}

// Labels are dropped when their tmux session holds no task any more — codex
// quit at a start-up screen, or the session was killed — once a minute has
// passed since the launch, so a collection that ran before codex appeared
// does not drop them.
func TestPendingLabels_DroppedWhenTheTmuxSessionHoldsNoTask(t *testing.T) {
	c := &pendingClock{now: time.Unix(1000, 0)}
	p := NewPendingLabels(c.Now, nil)
	p.Add("", "first", "task-0a1b2c3d", []string{"x"})
	log := &putLog{}

	c.advance(domainagent.PendingLabelsGrace - time.Second)
	p.Apply(pendingSnapshot(okHosts), log.put)
	c.advance(time.Second)
	p.Apply(pendingSnapshot([]PendingLabelsHost{{Name: ""}}), log.put)
	assert.Equal(t, 1, p.Len(), "kept while young, and while the host could not be collected")

	p.Apply(pendingSnapshot(okHosts), log.put)
	assert.Equal(t, 0, p.Len())
	p.Apply(pendingSnapshot(okHosts, firstInTmux("", "task-0a1b2c3d", "session-a")), log.put)
	assert.Empty(t, log.puts)
}

func TestPendingLabels_DroppedWithTheirHost(t *testing.T) {
	p := NewPendingLabels((&pendingClock{now: time.Unix(1000, 0)}).Now, nil)
	p.Add("build-box", "first", "task-0a1b2c3d", []string{"x"})
	p.Apply(pendingSnapshot([]PendingLabelsHost{{Name: "", Collected: true}}), (&putLog{}).put)
	assert.Equal(t, 0, p.Len(), "a host removed from ssh_connections")
}

func TestNewPendingLabels_DefaultsToTheWallClock(t *testing.T) {
	p := NewPendingLabels(nil, nil)
	p.Add("", "first", "task-a", []string{"x"})
	p.Apply(pendingSnapshot(okHosts), (&putLog{}).put)
	assert.Equal(t, 1, p.Len(), "a minute has not passed on the wall clock")
}

func TestPendingLabels_AddCopiesAndIgnoresNoLabels(t *testing.T) {
	p := NewPendingLabels((&pendingClock{now: time.Unix(1000, 0)}).Now, nil)
	p.Add("", "first", "task-a", nil)
	assert.Equal(t, 0, p.Len())
	labels := []string{"x"}
	p.Add("", "first", "task-b", labels)
	labels[0] = "changed"
	log := &putLog{}
	p.Apply(pendingSnapshot(okHosts, firstInTmux("", "task-b", "session-a")), log.put)
	require.Len(t, log.puts, 1)
	assert.Equal(t, []string{"x"}, log.puts[0].Labels)
}
