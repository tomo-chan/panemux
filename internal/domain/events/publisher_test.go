package events

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/domain/agent"
)

// fakeSource answers each host's collection only when the test hands
// it a result, so a test decides exactly when every observation finishes.
type fakeSource struct {
	answers map[string]chan hostAnswer
	calls   map[string]int
	// started receives a host name each time an observation of it begins.
	started chan string
	hosts   []string
	// ctxs records the context each observation ran under.
	ctxs []context.Context
	mu   sync.Mutex
}

type hostAnswer struct {
	result agent.HostResult
	tasks  []agent.Task
}

func newFakeSource(hosts ...string) *fakeSource {
	return &fakeSource{
		hosts:   hosts,
		answers: map[string]chan hostAnswer{},
		calls:   map[string]int{},
		started: make(chan string, 64),
	}
}

func (f *fakeSource) Hosts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.hosts...)
}

func (f *fakeSource) setHosts(hosts ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hosts = hosts
}

func (f *fakeSource) answerChan(name string) chan hostAnswer {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch := f.answers[name]
	if ch == nil {
		ch = make(chan hostAnswer)
		f.answers[name] = ch
	}
	return ch
}

func (f *fakeSource) CollectHostLive(ctx context.Context, name string) (agent.HostResult, []agent.Task) {
	ch := f.answerChan(name)
	f.mu.Lock()
	f.calls[name]++
	f.ctxs = append(f.ctxs, ctx)
	f.mu.Unlock()
	f.started <- name
	a := <-ch
	return a.result, a.tasks
}

func (f *fakeSource) callCount(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[name]
}

// answer waits for an observation of name to begin and finishes it.
func (f *fakeSource) answer(t *testing.T, name string, result agent.HostResult, observed ...agent.Task) {
	t.Helper()
	f.awaitStart(t, name)
	f.answerChan(name) <- hostAnswer{result: result, tasks: observed}
}

func (f *fakeSource) awaitStart(t *testing.T, name string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case got := <-f.started:
			if got == name {
				return
			}
			// Another host began; let the test answer it later.
			go func() { f.started <- got }()
			time.Sleep(time.Millisecond)
		case <-deadline:
			t.Fatalf("no observation of %q began", name)
		}
	}
}

func newTestPublisher(t *testing.T, src Source) *Publisher {
	t.Helper()
	p := New(src, Options{Interval: time.Millisecond, Buffer: 16})
	t.Cleanup(p.Close)
	return p
}

func nextFrame(t *testing.T, frames <-chan Frame) Frame {
	t.Helper()
	select {
	case f, ok := <-frames:
		require.True(t, ok, "the subscription was closed")
		return f
	case <-time.After(5 * time.Second):
		t.Fatal("no frame arrived")
		return Frame{}
	}
}

func assertNoFrame(t *testing.T, frames <-chan Frame) {
	t.Helper()
	select {
	case f := <-frames:
		t.Fatalf("unexpected frame %+v", f)
	case <-time.After(20 * time.Millisecond):
	}
}

func TestPublisher_FirstSubscriberStartsObservationWithPendingHosts(t *testing.T) {
	src := newFakeSource("gpu-box")
	p := newTestPublisher(t, src)

	snap, frames, cancel := p.Subscribe()
	defer cancel()

	assert.Equal(t, FrameSnapshot, snap.Type)
	assert.Len(t, snap.Epoch, 16)
	assert.Equal(t, []HostView{{Name: "", Status: HostPending}, {Name: "gpu-box", Status: HostPending}}, snap.Hosts)
	assert.Empty(t, snap.Tasks)

	src.answer(t, "gpu-box", okHost("gpu-box"), liveTask("gpu-box", "ssh:gpu-box:claude:a", agent.StateBusy))
	f := nextFrame(t, frames)
	assert.Equal(t, snap.Seq+1, f.Seq, "the first frame after a snapshot is seq + 1")
	assert.Equal(t, &HostView{Name: "gpu-box", Status: agent.HostOK}, f.Host)
	f = nextFrame(t, frames)
	assert.Equal(t, OpAdded, f.Op)
	assert.Equal(t, snap.Epoch, f.Epoch)
}

func TestPublisher_OneObservationServesEverySubscriber(t *testing.T) {
	src := newFakeSource()
	p := newTestPublisher(t, src)
	_, a, cancelA := p.Subscribe()
	defer cancelA()
	snapB, b, cancelB := p.Subscribe()
	defer cancelB()
	assert.Equal(t, []HostView{{Name: "", Status: HostPending}}, snapB.Hosts)

	src.answer(t, "", okHost(""), waitTask("", "local:claude:a", "input needed", "w1-x"))

	for _, frames := range []<-chan Frame{a, b} {
		assert.Equal(t, FrameHost, nextFrame(t, frames).Type)
		f := nextFrame(t, frames)
		assert.Equal(t, "w1-x", f.Task.WaitID)
	}
	src.awaitStart(t, "")
	assert.Equal(t, 2, src.callCount(""), "two subscribers do not double the observation")
}

func TestPublisher_ResubscriptionAfterHostMembershipChangeStartsAfterSnapshot(t *testing.T) {
	tests := []struct {
		name       string
		initial    []string
		after      []string
		answerHost string
		want       []HostView
	}{
		{
			name:       "addition",
			after:      []string{"new"},
			answerHost: "new",
			want:       []HostView{{Name: "", Status: HostPending}, {Name: "new", Status: HostPending}},
		},
		{
			name:       "removal",
			initial:    []string{"old"},
			answerHost: "",
			want:       []HostView{{Name: "", Status: HostPending}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := newFakeSource(tt.initial...)
			p := newTestPublisher(t, src)
			_, _, keepObserving := p.Subscribe()
			defer keepObserving()

			src.setHosts(tt.after...)
			snap, frames, cancel := p.Subscribe()
			defer cancel()

			assert.Equal(t, tt.want, snap.Hosts, "the membership change is already part of the snapshot")
			select {
			case f := <-frames:
				assert.Greater(t, f.Seq, snap.Seq, "a frame already included in the snapshot repeats its seq")
			case <-time.After(20 * time.Millisecond):
			}

			src.answer(t, tt.answerHost, okHost(tt.answerHost))
			f := nextFrame(t, frames)
			assert.Equal(t, snap.Seq+1, f.Seq, "the first published frame after the snapshot continues the sequence")
		})
	}
}

func TestPublisher_SlowHostDoesNotHoldUpOthers(t *testing.T) {
	src := newFakeSource("slow")
	p := newTestPublisher(t, src)
	_, frames, cancel := p.Subscribe()
	defer cancel()

	src.awaitStart(t, "slow")
	src.answer(t, "", okHost(""))
	assert.Equal(t, "", nextFrame(t, frames).Host.Name)
	src.answer(t, "", okHost(""), liveTask("", "local:claude:a", agent.StateBusy))
	assert.Equal(t, "local:claude:a", nextFrame(t, frames).Task.ID)

	// The slow host finally answers, with a failure.
	src.answerChan("slow") <- hostAnswer{result: agent.HostResult{Name: "slow", Status: agent.HostError, Error: "timeout"}}
	f := nextFrame(t, frames)
	assert.Equal(t, &HostView{Name: "slow", Status: agent.HostError, Error: "timeout"}, f.Host)
}

func TestPublisher_LastSubscriberLeavingStopsWithoutInterruptingAndKeepsModel(t *testing.T) {
	src := newFakeSource()
	p := newTestPublisher(t, src)
	_, frames, cancel := p.Subscribe()
	src.answer(t, "", okHost(""), waitTask("", "local:claude:a", "input needed", ""))
	nextFrame(t, frames)
	added := nextFrame(t, frames)
	waitID := added.Task.WaitID
	require.NotEmpty(t, waitID)

	// The next observation is in flight when the last subscriber leaves.
	src.awaitStart(t, "")
	cancel()
	_, open := <-frames
	assert.False(t, open, "cancel closes the subscription")
	src.mu.Lock()
	inFlight := src.ctxs[len(src.ctxs)-1]
	src.mu.Unlock()
	assert.NoError(t, inFlight.Err(), "stopping does not interrupt an observation in flight")
	src.answerChan("") <- hostAnswer{
		result: okHost(""), tasks: []agent.Task{liveTask("", "local:claude:a", agent.StateBusy)},
	}
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, 2, src.callCount(""), "no observation starts without a subscriber")

	// A reload: observation starts again from the kept model.
	snap, frames, cancel := p.Subscribe()
	defer cancel()
	assert.Equal(t, added.Seq+1, snap.Seq,
		"the result that arrived after stopping was discarded; only pending was published")
	assert.Equal(t, []HostView{{Name: "", Status: HostPending}}, snap.Hosts)
	require.Len(t, snap.Tasks, 1)
	assert.Equal(t, waitID, snap.Tasks[0].WaitID)

	src.answer(t, "", okHost(""), waitTask("", "local:claude:a", "input needed", ""))
	assert.Equal(t, agent.HostOK, nextFrame(t, frames).Host.Status)
	assertNoFrame(t, frames)
}

func TestPublisher_HostsAddedAndRemovedFromConfigArePickedUp(t *testing.T) {
	src := newFakeSource("old")
	p := newTestPublisher(t, src)
	_, frames, cancel := p.Subscribe()
	defer cancel()
	src.answer(t, "old", okHost("old"), liveTask("old", "ssh:old:claude:a", agent.StateBusy))
	nextFrame(t, frames)
	nextFrame(t, frames)

	src.setHosts("new")

	var got []Frame
	for len(got) < 3 {
		got = append(got, nextFrame(t, frames))
	}
	assert.Equal(t, OpRemoved, got[0].Op)
	assert.Equal(t, "ssh:old:claude:a", got[0].Task.ID)
	assert.Equal(t, Frame{Type: FrameHost, Epoch: got[0].Epoch, Seq: got[0].Seq + 1, Op: OpRemoved,
		Host: &HostView{Name: "old", Status: agent.HostOK}}, got[1])
	assert.Equal(t, &HostView{Name: "new", Status: HostPending}, got[2].Host)
	assert.Equal(t, OpAdded, got[2].Op)

	src.answer(t, "new", okHost("new"))
	assert.Equal(t, &HostView{Name: "new", Status: agent.HostOK}, nextFrame(t, frames).Host)
}

func TestPublisher_SubscriberThatCannotKeepUpIsClosedNotStalled(t *testing.T) {
	src := newFakeSource()
	p := New(src, Options{Interval: time.Millisecond, Buffer: 3})
	t.Cleanup(p.Close)
	_, slow, cancelSlow := p.Subscribe()
	defer cancelSlow()
	_, fast, cancelFast := p.Subscribe()
	defer cancelFast()

	src.answer(t, "", okHost(""),
		liveTask("", "local:claude:a", agent.StateBusy), liveTask("", "local:claude:b", agent.StateBusy))
	for i := 0; i < 3; i++ {
		nextFrame(t, fast)
	}
	src.answer(t, "", okHost(""),
		liveTask("", "local:claude:a", agent.StateIdle), liveTask("", "local:claude:b", agent.StateIdle))
	for i := 0; i < 2; i++ {
		assert.Equal(t, agent.StateIdle, nextFrame(t, fast).Task.State, "the subscriber keeping up is not held back")
	}

	for i := 0; i < 3; i++ {
		<-slow
	}
	_, open := <-slow
	assert.False(t, open, "a subscriber whose buffer overflowed is closed rather than given a gap")
}

func TestPublisher_CloseEndsSubscriptionsAndCancelsObservation(t *testing.T) {
	src := newFakeSource()
	p := New(src, Options{Interval: time.Millisecond})
	_, frames, cancel := p.Subscribe()
	src.awaitStart(t, "")

	p.Close()
	p.Close()
	cancel()

	_, open := <-frames
	assert.False(t, open)
	src.mu.Lock()
	ctx := src.ctxs[0]
	src.mu.Unlock()
	assert.Error(t, ctx.Err(), "shutting down cancels the observation in flight")
	_, closed, cancel2 := p.Subscribe()
	defer cancel2()
	_, open = <-closed
	assert.False(t, open, "a closed publisher hands out closed subscriptions")
}

func TestPublisher_DroppingTheLastSubscriberStopsObservation(t *testing.T) {
	src := newFakeSource()
	p := New(src, Options{Interval: time.Millisecond, Buffer: 1})
	t.Cleanup(p.Close)
	_, frames, cancel := p.Subscribe()
	defer cancel()

	src.answer(t, "", okHost(""), liveTask("", "local:claude:a", agent.StateBusy))

	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, 1, src.callCount(""), "nobody is left to observe for")
	<-frames
	_, open := <-frames
	assert.False(t, open)
}

func TestFrame_MarshalJSONWritesOnlyItsTypesFields(t *testing.T) {
	since := time.Date(2026, 10, 2, 9, 59, 58, 0, time.UTC)
	snap, err := json.Marshal(Frame{Type: FrameSnapshot, Epoch: testEpoch, Seq: 0})
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"snapshot","epoch":"`+testEpoch+`","seq":0,"hosts":[],"tasks":[],`+
		`"availability":[],"host_tools":[]}`, string(snap))

	task, err := json.Marshal(Frame{Type: FrameTask, Epoch: testEpoch, Seq: 5, Op: OpChanged, PrevState: agent.StateBusy,
		Task: &TaskView{ID: "local:claude:a", Agent: "claude", State: agent.StateWait, WaitingFor: "input needed",
			WaitID: "w1-x", StatusSince: &since, Location: agent.Location{Kind: agent.LocationOutside, PaneID: "pane-1"}}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"task","epoch":"`+testEpoch+`","seq":5,"op":"changed","prev_state":"busy",
		"task":{"id":"local:claude:a","host":"","agent":"claude","state":"wait","waiting_for":"input needed",
		"wait_id":"w1-x","status_since":"2026-10-02T09:59:58Z",
		"location":{"kind":"outside","pane_id":"pane-1","attachable":false}}}`, string(task))

	host, err := json.Marshal(Frame{Type: FrameHost, Epoch: testEpoch, Seq: 6, Op: OpAdded,
		Host: &HostView{Name: "gpu-box", Status: HostPending}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"host","epoch":"`+testEpoch+`","seq":6,"op":"added",
		"host":{"name":"gpu-box","status":"pending"}}`, string(host))

	availability, err := json.Marshal(Frame{Type: FrameAvailability, Epoch: testEpoch, Seq: 7,
		AvailabilityView: &AvailabilityView{Host: "gpu-box", Availability: []agent.Availability{{
			Agent: agent.ID("claude"), Capability: agent.Resume, Status: agent.Unavailable, Reason: agent.ReasonCLIMissing,
		}}}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"availability","epoch":"`+testEpoch+`","seq":7,"host":"gpu-box",
		"availability":[{"agent":"claude","capability":"resume","status":"unavailable",`+
		`"reason":"cli_missing"}]}`, string(availability))

	tool, err := json.Marshal(Frame{Type: FrameHostTool, Epoch: testEpoch, Seq: 8,
		HostTool: &HostToolView{Host: "gpu-box", Tool: "agmsg", Revision: 3,
			State: HostToolState{Status: "installed", Version: "1.2.3", AutoUpdate: true}}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"host_tool","epoch":"`+testEpoch+`","seq":8,"host":"gpu-box","tool":"agmsg",
		"revision":3,"state":{"status":"installed","version":"1.2.3","auto_update":true}}`, string(tool))
}

func TestNew_DefaultsAnUnsetOrInvalidIntervalAndBuffer(t *testing.T) {
	for _, opts := range []Options{{}, {Interval: -time.Second, Buffer: -1}} {
		p := New(newFakeSource(), opts)
		assert.Equal(t, 5*time.Second, p.opts.Interval)
		assert.Equal(t, 256, p.opts.Buffer)
		p.Close()
	}
	p := New(newFakeSource(), Options{Interval: time.Nanosecond, Buffer: 1})
	defer p.Close()
	assert.Equal(t, time.Nanosecond, p.opts.Interval, "a set interval is kept")
	assert.Equal(t, 1, p.opts.Buffer)
}

func TestPublisher_SubscriberReturningBeforeAnObservationEndsTakesItOver(t *testing.T) {
	src := newFakeSource()
	p := newTestPublisher(t, src)
	_, frames, cancel := p.Subscribe()
	src.answer(t, "", okHost(""), liveTask("", "local:claude:a", agent.StateBusy))
	nextFrame(t, frames)
	nextFrame(t, frames)

	// The last subscriber leaves while the next observation is in flight,
	// and a reload subscribes again before it ends.
	src.awaitStart(t, "")
	cancel()
	_, frames, cancel = p.Subscribe()
	defer cancel()
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, 2, src.callCount(""), "no second observation overlaps the one in flight")

	src.answerChan("") <- hostAnswer{
		result: okHost(""), tasks: []agent.Task{liveTask("", "local:claude:a", agent.StateIdle)},
	}
	assert.Equal(t, FrameHost, nextFrame(t, frames).Type)
	assert.Equal(t, agent.StateIdle, nextFrame(t, frames).Task.State,
		"the observation in flight serves the returning subscriber")
	src.awaitStart(t, "")
	assert.Equal(t, 3, src.callCount(""), "its loop goes on observing")
}

func TestPublisher_HostAddedAsTheLastSubscriberIsDroppedIsNotObserved(t *testing.T) {
	src := newFakeSource()
	p := New(src, Options{Interval: time.Millisecond, Buffer: 1})
	t.Cleanup(p.Close)
	_, frames, cancel := p.Subscribe()
	defer cancel()
	// pending→ok fills the buffer; the frame announcing gpu-box then drops
	// the only subscriber, which stops observation.
	src.answer(t, "", okHost(""))
	src.setHosts("gpu-box")
	assert.Eventually(t, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return !p.observing
	}, 2*time.Second, time.Millisecond)
	_ = frames

	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, 0, src.callCount("gpu-box"), "nobody is left to observe gpu-box for")
}

// A change panemux makes outside task observation (a record, a summary, a
// board message, a pane's session) reaches every subscriber as one numbered
// touch frame naming its topic, so receivers re-read it instead of polling.
func TestPublisher_TouchNumbersATopicFrameForEverySubscriber(t *testing.T) {
	p := newTestPublisher(t, newFakeSource())
	p.Touch(TopicSessions) // no subscriber: nothing is kept or numbered

	snapA, a, cancelA := p.Subscribe()
	defer cancelA()
	_, b, cancelB := p.Subscribe()
	defer cancelB()

	p.Touch(TopicTasks)
	for _, frames := range []<-chan Frame{a, b} {
		f := nextFrame(t, frames)
		assert.Equal(t, FrameTouch, f.Type)
		assert.Equal(t, TopicTasks, f.Topic)
		assert.Equal(t, snapA.Seq+1, f.Seq)
		assert.Equal(t, snapA.Epoch, f.Epoch)
	}
}

func TestFrame_TouchMarshalsItsTopicOnly(t *testing.T) {
	out, err := json.Marshal(Frame{Type: FrameTouch, Epoch: "e", Seq: 3, Topic: TopicSessions})
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"touch","epoch":"e","seq":3,"topic":"sessions"}`, string(out))
}

// A burst of touches (many changes at once) is one frame per
// topic, not one per row, so no subscriber falls behind and is closed.
func TestPublisher_TouchBurstIsOneFramePerTopic(t *testing.T) {
	p := New(newFakeSource(), Options{Interval: time.Millisecond, Buffer: 4, TouchDelay: 20 * time.Millisecond})
	t.Cleanup(p.Close)
	_, frames, cancel := p.Subscribe()
	defer cancel()

	for range 1000 {
		p.Touch(TopicSessions)
	}
	p.Touch(TopicTasks)

	got := map[Topic]int{}
	for range 2 {
		f := nextFrame(t, frames)
		got[f.Topic]++
	}
	assert.Equal(t, map[Topic]int{TopicSessions: 1, TopicTasks: 1}, got)
	assertNoFrame(t, frames)
}

func TestPublisher_TouchDelayDefaultsAndKeepsAGivenOne(t *testing.T) {
	p := New(newFakeSource(), Options{})
	t.Cleanup(p.Close)
	assert.Equal(t, defaultTouchDelay, p.opts.TouchDelay)
	q := New(newFakeSource(), Options{TouchDelay: time.Second})
	t.Cleanup(q.Close)
	assert.Equal(t, time.Second, q.opts.TouchDelay)
}

// Touches gathered for a subscriber that left before they were sent are
// dropped, and the next subscriber starts from its snapshot.
func TestPublisher_TouchesForASubscriberThatLeftAreDropped(t *testing.T) {
	p := New(newFakeSource(), Options{Interval: time.Millisecond, TouchDelay: 10 * time.Millisecond})
	t.Cleanup(p.Close)
	_, _, cancel := p.Subscribe()
	p.Touch(TopicTasks)
	cancel()
	time.Sleep(30 * time.Millisecond)
	snap, frames, cancel2 := p.Subscribe()
	defer cancel2()
	p.Touch(TopicSessions)
	f := nextFrame(t, frames)
	assert.Equal(t, TopicSessions, f.Topic)
	assert.Equal(t, snap.Seq+1, f.Seq, "nothing was numbered for the subscriber that left")
}

func TestPublisher_DerivedValueBeforeSubscriptionIsInTheSnapshot(t *testing.T) {
	src := newFakeSource()
	p := newTestPublisher(t, src)
	items := []agent.Availability{{
		Agent: agent.ID("codex"), Capability: agent.Resume, Status: agent.Unavailable, Reason: agent.ReasonCLIMissing,
	}}
	tool := HostToolView{Host: "", Tool: "panemux-agent", Revision: 4,
		State: HostToolState{Status: "installed", Version: "1.2.3"}}
	p.PublishAvailability("", func() []agent.Availability { return items })
	p.PublishHostTool(func() *HostToolView { return &tool })
	snap, frames, cancel := p.Subscribe()
	defer cancel()

	require.Len(t, snap.Availability, 1)
	assert.Equal(t, items, snap.Availability[0].Availability)
	require.Len(t, snap.HostTools, 1)
	assert.Equal(t, tool, snap.HostTools[0])
	items[0].Status = agent.Available
	p.PublishAvailability("", func() []agent.Availability { return items })
	f := nextFrame(t, frames)
	assert.Equal(t, FrameAvailability, f.Type)
	assert.Equal(t, snap.Seq+1, f.Seq)
	assert.Equal(t, items, f.AvailabilityView.Availability)

	tool.Revision = 5
	p.PublishHostTool(func() *HostToolView { return &tool })
	f = nextFrame(t, frames)
	assert.Equal(t, FrameHostTool, f.Type)
	assert.Equal(t, tool, *f.HostTool)
}

func TestPublisher_PublishHostToolRecomputesInsideTheStreamSerialization(t *testing.T) {
	p := newTestPublisher(t, newFakeSource())

	var stateMu sync.Mutex
	view := HostToolView{Host: "", Tool: "agmsg", State: HostToolState{Status: "missing"}}
	recompute := func() *HostToolView {
		stateMu.Lock()
		defer stateMu.Unlock()
		got := view
		return &got
	}

	read := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	paused := func() *HostToolView {
		got := recompute()
		once.Do(func() {
			close(read)
			<-release
		})
		return got
	}
	firstDone := make(chan struct{})
	go func() {
		p.PublishHostTool(paused)
		close(firstDone)
	}()
	select {
	case <-read:
	case <-time.After(5 * time.Second):
		t.Fatal("the first host-tool recompute never ran")
	}

	stateMu.Lock()
	view = HostToolView{Host: "", Tool: "agmsg", Revision: 1, State: HostToolState{Status: "installed"}}
	stateMu.Unlock()
	secondDone := make(chan struct{})
	go func() {
		p.PublishHostTool(recompute)
		close(secondDone)
	}()
	select {
	case <-secondDone:
		// A recompute outside the serialization publishes at once; releasing
		// the first then applies the stale view after it.
	case <-time.After(200 * time.Millisecond):
		// The serialized recompute waits for the paused one, as it must.
	}
	close(release)
	<-firstDone
	<-secondDone

	snap, _, cancel := p.Subscribe()
	defer cancel()
	require.Len(t, snap.HostTools, 1)
	assert.Equal(t, "installed", snap.HostTools[0].State.Status,
		"the newest recompute, not the paused one, is what the model keeps")
	assert.Equal(t, uint64(1), snap.HostTools[0].Revision)
}

func TestPublisher_PublishHostToolWithoutAKnownAnswerIsDropped(t *testing.T) {
	p := newTestPublisher(t, newFakeSource())
	p.PublishHostTool(func() *HostToolView { return nil })

	snap, _, cancel := p.Subscribe()
	defer cancel()
	assert.Empty(t, snap.HostTools, "a missing materialized answer is absence, not a fabricated state")
}

// A host-tool check can finish as the server shuts down: publishing into a
// closed publisher is dropped without blocking or panicking, the way Touch is.
func TestPublisher_PublishHostToolAfterCloseIsDropped(t *testing.T) {
	src := newFakeSource()
	p := New(src, Options{Interval: time.Millisecond})
	p.Close()
	p.PublishHostTool(func() *HostToolView {
		return &HostToolView{Host: "", Tool: "agmsg", State: HostToolState{Status: "installed"}}
	})

	_, closed, cancel := p.Subscribe()
	defer cancel()
	_, open := <-closed
	assert.False(t, open, "the close, not the late publish, is what a subscriber sees")
}

// A probe can finish as the server shuts down: publishing into a closed
// publisher is dropped without blocking or panicking, the way Touch is.
func TestPublisher_PublishAvailabilityAfterCloseIsDropped(t *testing.T) {
	src := newFakeSource()
	p := New(src, Options{Interval: time.Millisecond})
	p.Close()
	p.PublishAvailability("", func() []agent.Availability {
		return []agent.Availability{{
			Agent: agent.ID("codex"), Capability: agent.Resume, Status: agent.Available,
		}}
	})

	_, closed, cancel := p.Subscribe()
	defer cancel()
	_, open := <-closed
	assert.False(t, open, "the close, not the late publish, is what a subscriber sees")
}

// gatedHostsSource gates the host read behind a lock the test holds, the
// way the composed source's read enters the configuration lock a config
// writer holds while it publishes availability.
type gatedHostsSource struct {
	*fakeSource
	cfgMu   *sync.Mutex
	entered chan<- struct{}
	once    sync.Once
}

func (s *gatedHostsSource) Hosts() []string {
	s.once.Do(func() { close(s.entered) })
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	return s.fakeSource.Hosts()
}

// A config writer holds the configuration lock while its ForgetHost publishes
// availability. The publisher must never read the source's hosts with its own
// lock held: that read waits for the configuration lock, and the writer's
// publish waiting for the publisher lock is a deadlock (the ci e2e freeze on
// saving a dashboard host).
func TestPublisher_PublishingNeverWaitsBehindTheSourceHostRead(t *testing.T) {
	var cfgMu sync.Mutex
	entered := make(chan struct{})
	src := &gatedHostsSource{fakeSource: newFakeSource(), cfgMu: &cfgMu, entered: entered}
	p := newTestPublisher(t, src)

	cfgMu.Lock()
	subscribeDone := make(chan struct{})
	go func() {
		_, _, cancel := p.Subscribe()
		cancel()
		close(subscribeDone)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		cfgMu.Unlock()
		t.Fatal("the subscriber never read the hosts")
	}

	// The writer publishes while it still holds the lock. If the host read
	// happens under the publisher lock, this never returns: the subscriber
	// holds that lock waiting for cfgMu.
	published := make(chan struct{})
	go func() {
		p.PublishAvailability("gpu-box", func() []agent.Availability { return nil })
		close(published)
	}()
	select {
	case <-published:
	case <-time.After(2 * time.Second):
		cfgMu.Unlock()
		<-published
		t.Fatal("publishing deadlocked behind a host read waiting for the writer")
	}
	cfgMu.Unlock()
	<-subscribeDone
}

// The reconnect invalidation once overwrote the replacement probe's answer:
// its recompute read not_probed, paused before reaching the publisher, and
// was applied after the probe's available. The recompute now runs under the
// publisher lock, so the pause blocks the newer publication instead, and it
// is the newer recompute — reading the probe's answer — that is applied last.
func TestPublisher_PausedAvailabilityRecomputeCannotOverwriteANewerOne(t *testing.T) {
	src := newFakeSource()
	p := newTestPublisher(t, src)

	var stateMu sync.Mutex
	state := agent.AvailabilityUnknown
	recompute := func() []agent.Availability {
		stateMu.Lock()
		defer stateMu.Unlock()
		return []agent.Availability{{
			Agent: agent.ID("claude"), Capability: agent.Resume, Status: state,
		}}
	}

	// The invalidation's publication recomputes not_probed, then is paused.
	read := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	pausedRecompute := func() []agent.Availability {
		items := recompute()
		once.Do(func() {
			close(read)
			<-release
		})
		return items
	}
	invalidationDone := make(chan struct{})
	go func() {
		p.PublishAvailability("", pausedRecompute)
		close(invalidationDone)
	}()
	select {
	case <-read:
	case <-time.After(5 * time.Second):
		t.Fatal("the invalidation's recompute never ran")
	}

	// The replacement connection's probe answers before the paused
	// publication is released.
	stateMu.Lock()
	state = agent.Available
	stateMu.Unlock()
	probeDone := make(chan struct{})
	go func() {
		p.PublishAvailability("", recompute)
		close(probeDone)
	}()
	select {
	case <-probeDone:
		// A recompute running outside the serialization publishes at once;
		// the release below then applies the stale not_probed after it.
	case <-time.After(200 * time.Millisecond):
		// The serialized recompute waits for the paused one, as it must.
	}
	close(release)
	<-invalidationDone
	<-probeDone

	snap, _, cancel := p.Subscribe()
	defer cancel()
	require.Len(t, snap.Availability, 1)
	require.Len(t, snap.Availability[0].Availability, 1)
	assert.Equal(t, agent.Available, snap.Availability[0].Availability[0].Status,
		"the newest recompute, not the paused invalidation, is what the model keeps")
}

type hostIdentityTestSource struct {
	Source
	revision atomic.Uint64
}

func (s *hostIdentityTestSource) HostIdentityRevision(string) uint64 { return s.revision.Load() }

func TestPublisherTransientHostIdentityReplacementRetiresHostTools(t *testing.T) {
	base := newFakeSource("gpu-box")
	src := &hostIdentityTestSource{Source: base}
	p := New(src, Options{Interval: time.Hour, Buffer: 16})
	t.Cleanup(p.Close)
	_, frames, cancel := p.Subscribe()
	defer cancel()

	p.PublishHostTool(func() *HostToolView {
		return &HostToolView{Host: "gpu-box", Tool: "agmsg", Revision: 1,
			State: HostToolState{Status: "installed", Version: "1.2.0"}}
	})
	require.Equal(t, FrameHostTool, nextFrame(t, frames).Type)

	// The configured host was removed and added back before this membership
	// synchronization, so its name set is unchanged and only its identity
	// revision shows the replacement.
	src.revision.Add(2)
	p.mu.Lock()
	p.syncHostsLocked([]string{"gpu-box"}, nil)
	snap := p.model.snapshot()
	p.mu.Unlock()

	removed := nextFrame(t, frames)
	require.Equal(t, FrameHost, removed.Type)
	require.Equal(t, OpRemoved, removed.Op)
	require.Equal(t, "gpu-box", removed.Host.Name)
	added := nextFrame(t, frames)
	require.Equal(t, FrameHost, added.Type)
	require.Equal(t, OpAdded, added.Op)
	require.Equal(t, HostPending, added.Host.Status)
	require.Empty(t, snap.HostTools, "the old identity's tool answer is not resurrected in a later snapshot")
}

func TestPublisherHostToolIdentityIsBaselinedBeforeFirstSynchronization(t *testing.T) {
	base := newFakeSource("gpu-box")
	src := &hostIdentityTestSource{Source: base}
	p := New(src, Options{Interval: time.Hour, Buffer: 16})
	t.Cleanup(p.Close)

	p.PublishHostTool(func() *HostToolView {
		return &HostToolView{Host: "gpu-box", Tool: "agmsg", State: HostToolState{Status: "installed"}}
	})
	src.revision.Store(1)

	snap, _, cancel := p.Subscribe()
	defer cancel()
	require.Empty(t, snap.HostTools,
		"an answer published before the first host sync still retires with a replaced identity")
}
