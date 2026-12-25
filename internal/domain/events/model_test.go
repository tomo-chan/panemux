package events

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/domain/agent"
)

const testEpoch = "0123456789abcdef"

func okHost(name string) agent.HostResult {
	at := time.Unix(100, 0)
	return agent.HostResult{Name: name, Status: agent.HostOK, CollectedAt: &at}
}

func liveTask(host, id string, state agent.State) agent.Task {
	since := time.Unix(50, 0).UTC()
	return agent.Task{
		ID: id, Host: host, Agent: "claude", SessionID: "s-" + id, CWD: "/workspace/user/project",
		State: state, StatusSince: &since, PID: 4242,
		Location: agent.Location{Kind: agent.LocationTmux, TmuxSession: "work", Attachable: true},
	}
}

func waitTask(host, id, waitingFor, signature string) agent.Task {
	t := liveTask(host, id, agent.StateWait)
	t.WaitingFor = waitingFor
	t.WaitSignature = signature
	return t
}

// startedModel is a model observing the panemux host only, whose first
// answer has been applied with agent.
func startedModel(t *testing.T, observed ...agent.Task) *eventModel {
	t.Helper()
	m := newEventModel(testEpoch)
	m.syncHosts([]string{""})
	m.applyHost("", okHost(""), observed)
	return m
}

func TestEventModel_NewHostIsAddedPendingThenOK(t *testing.T) {
	m := newEventModel(testEpoch)

	frames := m.syncHosts([]string{"gpu-box", ""})
	require.Len(t, frames, 2)
	assert.Equal(t, Frame{Type: FrameHost, Epoch: testEpoch, Seq: 1, Op: OpAdded,
		Host: &HostView{Name: "", Status: HostPending}}, frames[0])
	assert.Equal(t, Frame{Type: FrameHost, Epoch: testEpoch, Seq: 2, Op: OpAdded,
		Host: &HostView{Name: "gpu-box", Status: HostPending}}, frames[1])

	frames = m.applyHost("gpu-box", okHost("gpu-box"), nil)
	require.Len(t, frames, 1)
	assert.Equal(t, Frame{Type: FrameHost, Epoch: testEpoch, Seq: 3, Op: OpChanged,
		Host: &HostView{Name: "gpu-box", Status: agent.HostOK}}, frames[0])

	assert.Empty(t, m.syncHosts([]string{"", "gpu-box"}), "a known host is not added again")
	assert.Empty(t, m.applyHost("gpu-box", okHost("gpu-box"), nil), "an unchanged host publishes nothing")
}

func TestEventModel_TaskAddedCarriesItsViewOnly(t *testing.T) {
	m := newEventModel(testEpoch)
	m.syncHosts([]string{""})
	task := liveTask("", "local:claude:a", agent.StateBusy)
	task.StartedAt = &time.Time{}
	task.Log = &agent.LogVersion{ModTime: 1, Size: 2}
	task.WaitingFor = "stale text from a previous wait"

	frames := m.applyHost("", okHost(""), []agent.Task{task})

	require.Len(t, frames, 2)
	assert.Equal(t, OpChanged, frames[0].Op)
	assert.Equal(t, Frame{Type: FrameTask, Epoch: testEpoch, Seq: 3, Op: OpAdded, Task: &TaskView{
		ID: "local:claude:a", Host: "", Agent: "claude", SessionID: "s-local:claude:a",
		CWD: "/workspace/user/project", State: agent.StateBusy, StatusSince: task.StatusSince,
		Location: agent.Location{Kind: agent.LocationTmux, TmuxSession: "work", Attachable: true},
	}}, frames[1], "waiting_for is dropped outside wait; pid, start and log are not part of the view")
}

func TestEventModel_RecollectionWithoutChangePublishesNothing(t *testing.T) {
	m := startedModel(t, liveTask("", "local:claude:a", agent.StateBusy))
	again := liveTask("", "local:claude:a", agent.StateBusy)
	later := time.Unix(51, 0).UTC()
	again.StatusSince = &later
	again.PID = 9999
	again.Log = &agent.LogVersion{ModTime: 5, Size: 6}

	assert.Empty(t, m.applyHost("", okHost(""), []agent.Task{again}))

	snap := m.snapshot()
	require.Len(t, snap.Tasks, 1)
	assert.Equal(t, &later, snap.Tasks[0].StatusSince, "the snapshot carries the latest status_since")
	assert.Equal(t, uint64(3), snap.Seq)
}

func TestEventModel_StateTransitionIsOneChangedFrame(t *testing.T) {
	m := startedModel(t, liveTask("", "local:claude:a", agent.StateBusy))

	frames := m.applyHost("", okHost(""), []agent.Task{waitTask("", "local:claude:a", "input needed", "w1-abc")})

	require.Len(t, frames, 1)
	f := frames[0]
	assert.Equal(t, FrameTask, f.Type)
	assert.Equal(t, OpChanged, f.Op)
	assert.Equal(t, uint64(4), f.Seq)
	assert.Equal(t, agent.StateBusy, f.PrevState)
	assert.Equal(t, agent.StateWait, f.Task.State)
	assert.Equal(t, "input needed", f.Task.WaitingFor)
	assert.Equal(t, "w1-abc", f.Task.WaitID)

	assert.Empty(t, m.applyHost("", okHost(""), []agent.Task{waitTask("", "local:claude:a", "input needed", "w1-abc")}),
		"the same signed wait observed again is not a change")

	frames = m.applyHost("", okHost(""), []agent.Task{liveTask("", "local:claude:a", agent.StateBusy)})
	require.Len(t, frames, 1)
	assert.Equal(t, agent.StateWait, frames[0].PrevState)
	assert.Empty(t, frames[0].Task.WaitID)
	assert.Empty(t, frames[0].Task.WaitingFor)
}

func TestEventModel_UnsignedWaitID(t *testing.T) {
	m := startedModel(t, liveTask("", "local:claude:a", agent.StateBusy))

	frames := m.applyHost("", okHost(""), []agent.Task{waitTask("", "local:claude:a", "input needed", "")})
	require.Len(t, frames, 1)
	assert.Equal(t, "e1-"+testEpoch+"-4", frames[0].Task.WaitID, "the stream position the wait was first observed at")

	assert.Empty(t, m.applyHost("", okHost(""), []agent.Task{waitTask("", "local:claude:a", "input needed", "")}),
		"staying in the same wait keeps the id")

	frames = m.applyHost("", okHost(""), []agent.Task{waitTask("", "local:claude:a", "permission", "")})
	require.Len(t, frames, 1, "a different waiting_for is another wait")
	assert.Equal(t, agent.StateWait, frames[0].PrevState)
	assert.Equal(t, "e1-"+testEpoch+"-5", frames[0].Task.WaitID)

	m.applyHost("", okHost(""), []agent.Task{liveTask("", "local:claude:a", agent.StateBusy)})
	frames = m.applyHost("", okHost(""), []agent.Task{waitTask("", "local:claude:a", "permission", "")})
	require.Len(t, frames, 1)
	assert.Equal(t, "e1-"+testEpoch+"-7", frames[0].Task.WaitID, "a wait left and entered again gets a new id")
}

func TestEventModel_SignedAndUnsignedWaitIDsDoNotMix(t *testing.T) {
	m := startedModel(t, waitTask("", "local:claude:a", "input needed", ""))
	unsigned := m.snapshot().Tasks[0].WaitID
	require.Equal(t, "e1-"+testEpoch+"-3", unsigned)

	frames := m.applyHost("", okHost(""), []agent.Task{waitTask("", "local:claude:a", "input needed", "w1-x")})
	require.Len(t, frames, 1)
	assert.Equal(t, "w1-x", frames[0].Task.WaitID)

	frames = m.applyHost("", okHost(""), []agent.Task{waitTask("", "local:claude:a", "input needed", "")})
	require.Len(t, frames, 1, "losing the signature never brings a signature back as an unsigned id")
	assert.Equal(t, "e1-"+testEpoch+"-5", frames[0].Task.WaitID)
}

func TestEventModel_ChangeOtherThanStateIsChangedWithSameState(t *testing.T) {
	m := startedModel(t, liveTask("", "local:claude:a", agent.StateIdle))
	moved := liveTask("", "local:claude:a", agent.StateIdle)
	moved.CWD = "/workspace/user/other"

	frames := m.applyHost("", okHost(""), []agent.Task{moved})

	require.Len(t, frames, 1)
	assert.Equal(t, OpChanged, frames[0].Op)
	assert.Equal(t, agent.StateIdle, frames[0].PrevState)
	assert.Equal(t, "/workspace/user/other", frames[0].Task.CWD)
}

func TestEventModel_RemovedAndAddedFramesAreOrdered(t *testing.T) {
	m := startedModel(t, liveTask("", "local:claude:b", agent.StateBusy), liveTask("", "local:claude:d", agent.StateIdle))

	frames := m.applyHost("", okHost(""), []agent.Task{
		liveTask("", "local:claude:c", agent.StateBusy),
		liveTask("", "local:claude:a", agent.StateRun),
		liveTask("", "local:claude:d", agent.StateBusy),
	})

	require.Len(t, frames, 4)
	assert.Equal(t, OpRemoved, frames[0].Op)
	assert.Equal(t, "local:claude:b", frames[0].Task.ID)
	assert.Equal(t, agent.StateBusy, frames[0].PrevState, "removed carries the state last observed")
	assert.Equal(t, OpAdded, frames[1].Op)
	assert.Equal(t, "local:claude:a", frames[1].Task.ID)
	assert.Equal(t, OpAdded, frames[2].Op)
	assert.Equal(t, "local:claude:c", frames[2].Task.ID)
	assert.Equal(t, OpChanged, frames[3].Op)
	assert.Equal(t, "local:claude:d", frames[3].Task.ID)
	for i, f := range frames {
		assert.Equal(t, uint64(5+i), f.Seq)
	}
}

func TestEventModel_FailingHostKeepsItsTasksAndPublishesOnlyItsStatus(t *testing.T) {
	m := newEventModel(testEpoch)
	m.syncHosts([]string{"", "gpu-box"})
	m.applyHost("gpu-box", okHost("gpu-box"),
		[]agent.Task{waitTask("gpu-box", "ssh:gpu-box:claude:a", "input needed", "")})
	m.applyHost("", okHost(""), []agent.Task{liveTask("", "local:claude:z", agent.StateBusy)})
	before := m.snapshot()

	failed := agent.HostResult{Name: "gpu-box", Status: agent.HostError, Error: "dial: timeout"}
	frames := m.applyHost("gpu-box", failed, nil)
	require.Len(t, frames, 1)
	assert.Equal(t, Frame{Type: FrameHost, Epoch: testEpoch, Seq: before.Seq + 1, Op: OpChanged,
		Host: &HostView{Name: "gpu-box", Status: agent.HostError, Error: "dial: timeout"}}, frames[0])
	assert.Empty(t, m.applyHost("gpu-box", failed, nil),
		"the same failure again is not a change")

	frames = m.applyHost("gpu-box", agent.HostResult{Name: "gpu-box", Status: agent.HostConnecting}, nil)
	require.Len(t, frames, 1)
	assert.Equal(t, &HostView{Name: "gpu-box", Status: agent.HostConnecting}, frames[0].Host)

	snap := m.snapshot()
	assert.Equal(t, before.Tasks, snap.Tasks, "tasks stay as last observed while their host fails")

	// The host answers again: the difference from what was kept is published,
	// and the still-unsigned wait keeps its id.
	frames = m.applyHost("gpu-box", okHost("gpu-box"), []agent.Task{
		waitTask("gpu-box", "ssh:gpu-box:claude:a", "input needed", ""),
		liveTask("gpu-box", "ssh:gpu-box:claude:b", agent.StateIdle),
	})
	require.Len(t, frames, 2)
	assert.Equal(t, FrameHost, frames[0].Type)
	assert.Equal(t, agent.HostOK, frames[0].Host.Status)
	assert.Equal(t, OpAdded, frames[1].Op)
	assert.Equal(t, "ssh:gpu-box:claude:b", frames[1].Task.ID)
	assert.Equal(t, before.Tasks[0].WaitID, m.snapshot().Tasks[0].WaitID)
}

func TestEventModel_RemovedHostRemovesItsTasksThenItself(t *testing.T) {
	m := newEventModel(testEpoch)
	m.syncHosts([]string{"", "gpu-box"})
	m.applyHost("gpu-box", okHost("gpu-box"), []agent.Task{
		liveTask("gpu-box", "ssh:gpu-box:claude:a", agent.StateBusy),
		liveTask("gpu-box", "ssh:gpu-box:claude:b", agent.StateIdle),
	})
	m.applyHost("", okHost(""), []agent.Task{liveTask("", "local:claude:z", agent.StateBusy)})

	frames := m.syncHosts([]string{""})

	require.Len(t, frames, 3)
	assert.Equal(t, OpRemoved, frames[0].Op)
	assert.Equal(t, "ssh:gpu-box:claude:a", frames[0].Task.ID)
	assert.Equal(t, "ssh:gpu-box:claude:b", frames[1].Task.ID)
	assert.Equal(t, Frame{Type: FrameHost, Epoch: testEpoch, Seq: frames[1].Seq + 1, Op: OpRemoved,
		Host: &HostView{Name: "gpu-box", Status: agent.HostOK}}, frames[2])
	assert.Empty(t, m.applyHost("gpu-box", okHost("gpu-box"), nil), "a result for a removed host is dropped")

	snap := m.snapshot()
	assert.Equal(t, []HostView{{Name: "", Status: agent.HostOK}}, snap.Hosts)
	require.Len(t, snap.Tasks, 1)
	assert.Equal(t, "local:claude:z", snap.Tasks[0].ID)
}

func TestEventModel_MarkPendingOnlyChangesHostsNotAlreadyPending(t *testing.T) {
	m := newEventModel(testEpoch)
	m.syncHosts([]string{"", "gpu-box"})
	m.applyHost("", okHost(""), []agent.Task{waitTask("", "local:claude:a", "input needed", "")})

	frames := m.markPending()

	require.Len(t, frames, 1)
	assert.Equal(t, &HostView{Name: "", Status: HostPending}, frames[0].Host)
	assert.Len(t, m.snapshot().Tasks, 1, "pending keeps the tasks")
}

func TestEventModel_SnapshotOrdersHostsAndTasks(t *testing.T) {
	m := newEventModel(testEpoch)
	empty := m.snapshot()
	assert.Equal(t, FrameSnapshot, empty.Type)
	assert.Equal(t, uint64(0), empty.Seq)
	assert.NotNil(t, empty.Hosts)
	assert.NotNil(t, empty.Tasks)

	m.syncHosts([]string{"b-host", "", "a-host"})
	m.applyHost("b-host", okHost("b-host"), []agent.Task{liveTask("b-host", "ssh:b-host:claude:a", agent.StateBusy)})
	m.applyHost("", okHost(""), []agent.Task{liveTask("", "local:claude:z", agent.StateBusy)})

	snap := m.snapshot()
	assert.Equal(t, []HostView{
		{Name: "", Status: agent.HostOK}, {Name: "a-host", Status: HostPending}, {Name: "b-host", Status: agent.HostOK},
	}, snap.Hosts)
	require.Len(t, snap.Tasks, 2)
	assert.Equal(t, "local:claude:z", snap.Tasks[0].ID)
	assert.Equal(t, "ssh:b-host:claude:a", snap.Tasks[1].ID)
	assert.Equal(t, uint64(7), snap.Seq)
}

func TestEventModel_AvailabilityIsPublishedOnceAndSnapshotted(t *testing.T) {
	m := newEventModel(testEpoch)
	m.syncHosts([]string{""})
	items := []agent.Availability{{Agent: agent.ID("claude"), Capability: agent.Launch, Status: agent.Available}}

	frames := m.applyAvailability("", items)
	require.Len(t, frames, 1)
	assert.Equal(t, FrameAvailability, frames[0].Type)
	assert.Equal(t, "", frames[0].AvailabilityView.Host)
	assert.Equal(t, items, frames[0].AvailabilityView.Availability)
	assert.Equal(t, uint64(2), frames[0].Seq)

	same := append([]agent.Availability(nil), items...)
	assert.Empty(t, m.applyAvailability("", same), "the same answer is not a change")
	snap := m.snapshot()
	require.Len(t, snap.Availability, 1)
	assert.Equal(t, items, snap.Availability[0].Availability)

	changed := []agent.Availability{{
		Agent: agent.ID("claude"), Capability: agent.Launch, Status: agent.Unavailable, Reason: agent.ReasonCLIMissing,
	}}
	frames = m.applyAvailability("", changed)
	require.Len(t, frames, 1)
	assert.Equal(t, uint64(3), frames[0].Seq)
	assert.Equal(t, changed, frames[0].AvailabilityView.Availability)
}

func TestEventModel_HostToolIsPublishedOnceAndSnapshotted(t *testing.T) {
	m := newEventModel(testEpoch)
	m.syncHosts([]string{""})
	view := HostToolView{Host: "", Tool: "codex-hook", Revision: 2,
		State: HostToolState{Status: "installed", Version: "1.2.3", AutoUpdate: true}}

	frames := m.applyHostTool(view)
	require.Len(t, frames, 1)
	assert.Equal(t, FrameHostTool, frames[0].Type)
	assert.Equal(t, view, *frames[0].HostTool)
	assert.Equal(t, uint64(2), frames[0].Seq)

	assert.Empty(t, m.applyHostTool(view), "the same state and revision are not a change")
	snap := m.snapshot()
	require.Len(t, snap.HostTools, 1)
	assert.Equal(t, view, snap.HostTools[0])

	view.State.AutoUpdated = true
	frames = m.applyHostTool(view)
	require.Len(t, frames, 1)
	assert.Equal(t, uint64(3), frames[0].Seq)
	assert.Equal(t, view, *frames[0].HostTool)
}

func TestEventModel_RemovingAHostDropsItsDerivedValuesFromTheSnapshot(t *testing.T) {
	m := newEventModel(testEpoch)
	m.syncHosts([]string{"", "gpu-box"})
	m.applyAvailability("gpu-box", []agent.Availability{{
		Agent: agent.ID("claude"), Capability: agent.Resume, Status: agent.Available,
	}})
	tool := HostToolView{Host: "gpu-box", Tool: "agmsg", Revision: 1, State: HostToolState{Status: "installed"}}
	m.applyHostTool(tool)
	m.syncHosts([]string{""})

	snap := m.snapshot()
	assert.Empty(t, snap.Availability)
	assert.Empty(t, snap.HostTools)

	late := []agent.Availability{{
		Agent: agent.ID("claude"), Capability: agent.Resume, Status: agent.Unavailable, Reason: agent.ReasonCLIMissing,
	}}
	assert.Empty(t, m.applyAvailability("gpu-box", late), "a probe that answers after the removal stays dropped")
	assert.Empty(t, m.applyHostTool(tool), "a tool state that answers after the removal stays dropped")
	m.syncHosts([]string{"", "gpu-box"})
	assert.Empty(t, m.snapshot().Availability, "a re-added host waits for a fresh answer")
	assert.Empty(t, m.snapshot().HostTools, "a re-added host waits for fresh tool states")

	frames := m.applyAvailability("gpu-box", late)
	require.Len(t, frames, 1, "an answer observed after the host returns is fresh")
	assert.Equal(t, late, frames[0].AvailabilityView.Availability)
	frames = m.applyHostTool(tool)
	require.Len(t, frames, 1, "a tool state observed after the host returns is fresh")
	assert.Equal(t, tool, *frames[0].HostTool)
}
