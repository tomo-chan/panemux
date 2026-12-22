package taskevents_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/taskevents"
)

// These tests pin which frames a subscriber receives for a sequence of
// observations of the panemux host, through the package's public API only
// (New, Subscribe, the Source interface). They are the characterization the
// event stream is rebuilt against (docs/decisions/ideal-architecture.md).

// stepSource answers each observation with the next step the test hands it,
// and reports when an observation begins: by then the previous step's frames
// are published.
type stepSource struct {
	answers chan observation
	started chan struct{}
}

type observation struct {
	result domainagent.HostResult
	tasks  []domainagent.Task
}

func (s *stepSource) Hosts() []string { return nil }

func (s *stepSource) CollectHostLive(ctx context.Context, _ string) (domainagent.HostResult, []domainagent.Task) {
	select {
	case s.started <- struct{}{}:
	case <-ctx.Done():
		return domainagent.HostResult{}, nil
	}
	select {
	case a := <-s.answers:
		return a.result, a.tasks
	case <-ctx.Done():
		return domainagent.HostResult{}, nil
	}
}

func ok(list ...domainagent.Task) observation {
	return observation{result: domainagent.HostResult{Status: domainagent.HostOK}, tasks: list}
}

func failed(msg string) observation {
	return observation{result: domainagent.HostResult{Status: domainagent.HostError, Error: msg}}
}

func task(id string, state domainagent.State) domainagent.Task {
	return domainagent.Task{ID: id, Agent: "claude", State: state, Location: domainagent.Location{Kind: domainagent.LocationNone}}
}

func waiting(id, waitingFor, signature string) domainagent.Task {
	t := task(id, domainagent.StateWait)
	t.WaitingFor, t.WaitSignature = waitingFor, signature
	return t
}

func since(t domainagent.Task, at time.Time) domainagent.Task {
	t.StatusSince = &at
	return t
}

// render is a frame as the tables write it. A wait ID that is one of the
// case's own signatures is written as it is; any other is written by the
// order it first appeared in (#1, #2, ...), so a table compares the IDs with
// one another without fixing how they are made.
func render(t *testing.T, ids waitIDs, f taskevents.Frame) string {
	t.Helper()
	if f.Type == taskevents.FrameHost {
		return strings.TrimSpace(fmt.Sprintf("host %s %q %s %s", f.Op, f.Host.Name, f.Host.Status, f.Host.Error))
	}
	require.Equal(t, taskevents.FrameTask, f.Type)
	parts := []string{"task", string(f.Op), f.Task.ID, string(f.Task.State)}
	if f.PrevState != "" {
		parts = append(parts, "prev="+string(f.PrevState))
	}
	if f.Task.WaitingFor != "" {
		parts = append(parts, "for="+f.Task.WaitingFor)
	}
	if id := f.Task.WaitID; id != "" {
		parts = append(parts, "wait="+ids.label(id))
	}
	return strings.Join(parts, " ")
}

// waitIDs labels the wait IDs one case sees.
type waitIDs struct {
	signatures map[string]bool
	seen       map[string]string
}

func newWaitIDs(steps []observation) waitIDs {
	ids := waitIDs{signatures: map[string]bool{}, seen: map[string]string{}}
	for _, step := range steps {
		for _, task := range step.tasks {
			if task.WaitSignature != "" {
				ids.signatures[task.WaitSignature] = true
			}
		}
	}
	return ids
}

func (ids waitIDs) label(id string) string {
	if ids.signatures[id] {
		return id
	}
	if _, ok := ids.seen[id]; !ok {
		ids.seen[id] = fmt.Sprintf("#%d", len(ids.seen)+1)
	}
	return ids.seen[id]
}

// elsewhere is t in a tmux pane: a change that is not its state.
func elsewhere(t domainagent.Task) domainagent.Task {
	t.Location = domainagent.Location{Kind: domainagent.LocationTmux, TmuxSession: "work"}
	return t
}

var charT0 = time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)

var frameCases = []struct {
	name  string
	steps []observation
	want  [][]string // the frames each step publishes
}{
	{
		name:  "a task is added, changes and is removed",
		steps: []observation{ok(task("t1", domainagent.StateBusy)), ok(waiting("t1", "approve", "sig-1")), ok()},
		want: [][]string{
			{`host changed "" ok`, "task added t1 busy"},
			{"task changed t1 wait prev=busy for=approve wait=sig-1"},
			{"task removed t1 wait prev=wait for=approve wait=sig-1"},
		},
	},
	{
		name: "a change of status_since alone publishes nothing",
		steps: []observation{
			ok(since(task("t1", domainagent.StateBusy), charT0)), ok(since(task("t1", domainagent.StateBusy), charT0.Add(time.Minute))),
		},
		want: [][]string{{`host changed "" ok`, "task added t1 busy"}, nil},
	},
	{
		name: "a stopped task is not published, and stopping removes it",
		steps: []observation{
			ok(task("t1", domainagent.StateStop)), ok(task("t1", domainagent.StateBusy)), ok(task("t1", domainagent.StateStop)),
		},
		want: [][]string{{`host changed "" ok`}, {"task added t1 busy"}, {"task removed t1 busy prev=busy"}},
	},
	{
		name:  "a host that fails keeps its tasks",
		steps: []observation{ok(task("t1", domainagent.StateBusy)), failed("boom"), ok(task("t1", domainagent.StateBusy))},
		want: [][]string{
			{`host changed "" ok`, "task added t1 busy"},
			{`host changed "" error boom`},
			{`host changed "" ok`},
		},
	},
	{
		name: "an unsigned wait keeps its ID while it lasts and gets a new one when it changes",
		steps: []observation{
			ok(waiting("t1", "a question", "")), ok(waiting("t1", "a question", "")),
			ok(elsewhere(waiting("t1", "a question", ""))),
			ok(elsewhere(waiting("t1", "another question", ""))), ok(task("t1", domainagent.StateBusy)),
			ok(waiting("t1", "another question", "")),
		},
		want: [][]string{
			{`host changed "" ok`, "task added t1 wait for=a question wait=#1"},
			nil,
			{"task changed t1 wait prev=wait for=a question wait=#1"},
			{"task changed t1 wait prev=wait for=another question wait=#2"},
			{"task changed t1 busy prev=wait"},
			{"task changed t1 wait prev=busy for=another question wait=#3"},
		},
	},
	{
		name:  "outside a wait, what it waits for is not published",
		steps: []observation{ok(func() domainagent.Task { t := waiting("t1", "x", "s"); t.State = domainagent.StateBusy; return t }())},
		want:  [][]string{{`host changed "" ok`, "task added t1 busy"}},
	},
	{
		name:  "of two tasks with one ID, the first is published",
		steps: []observation{ok(task("t1", domainagent.StateBusy), task("t1", domainagent.StateIdle), task("t0", domainagent.StateIdle))},
		want:  [][]string{{`host changed "" ok`, "task added t0 idle", "task added t1 busy"}},
	},
}

func TestCharacterization_ObservationsToFrames(t *testing.T) {
	for _, tt := range frameCases {
		t.Run(tt.name, func(t *testing.T) {
			src := &stepSource{answers: make(chan observation), started: make(chan struct{})}
			p := taskevents.New(src, taskevents.Options{Interval: time.Millisecond, Buffer: 64})
			defer func() { p.Close(); p.Wait() }()
			snap, frames, cancel := p.Subscribe()
			defer cancel()
			require.Equal(t, []taskevents.HostView{{Name: "", Status: taskevents.HostPending}}, snap.Hosts)
			require.Empty(t, snap.Tasks)

			seq, ids := snap.Seq, newWaitIDs(tt.steps)
			awaitObservation(t, src)
			for i, step := range tt.steps {
				src.answers <- step
				// The next observation begins after the step's frames are out.
				awaitObservation(t, src)
				var got []string
				for drained := false; !drained; {
					select {
					case f := <-frames:
						seq++
						require.Equal(t, seq, f.Seq, "frames are numbered one after another")
						require.Equal(t, snap.Epoch, f.Epoch)
						got = append(got, render(t, ids, f))
					default:
						drained = true
					}
				}
				assert.Equal(t, tt.want[i], got, "step %d", i)
			}
		})
	}
}

func awaitObservation(t *testing.T, src *stepSource) {
	t.Helper()
	select {
	case <-src.started:
	case <-time.After(5 * time.Second):
		t.Fatal("no observation began")
	}
}
