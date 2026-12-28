package events

import (
	"context"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/domain/agent"
	"sync"
	"testing"
	"time"
)

type collectionModeSource struct {
	live, full map[string]int
	mu         sync.Mutex
}

func newCollectionModeSource() *collectionModeSource {
	return &collectionModeSource{live: map[string]int{}, full: map[string]int{}}
}
func (s *collectionModeSource) Hosts() []string { return []string{"dev", "unused"} }
func (s *collectionModeSource) CollectHostLive(_ context.Context, name string) (agent.HostResult, []agent.Task) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live[name]++
	return okHost(name), nil
}
func (s *collectionModeSource) CollectHostSnapshot(_ context.Context, name string) (agent.HostResult, []agent.Task) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.full[name]++
	return okHost(name), []agent.Task{{ID: name + ":stopped", Host: name, State: agent.StateStop}}
}
func (s *collectionModeSource) counts(name string) (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live[name], s.full[name]
}

func TestSubscriptionsUseLiveCollectionsAndRestRequestsFullWithoutOverlap(t *testing.T) {
	src := newCollectionModeSource()
	p := New(src, Options{Interval: 20 * time.Millisecond})
	defer func() { p.Close(); p.Wait() }()
	_, _, cancel := p.Subscribe()
	defer cancel()
	require.Eventually(t, func() bool { live, _ := src.counts(""); return live >= 1 }, time.Second, time.Millisecond)
	_, full := src.counts("")
	assert.Zero(t, full)
	snapshot := requestSnapshot(context.Background(), t, p)
	require.Len(t, snapshot.Tasks, 3)
	_, full = src.counts("")
	assert.Equal(t, 1, full)
	assert.Len(t, requestSnapshot(context.Background(), t, p).Tasks, 3)
	_, full = src.counts("")
	assert.Equal(t, 1, full, "a cached REST read does not overlap collection")
	require.Eventually(t, func() bool { live, _ := src.counts(""); return live >= 3 }, time.Second, time.Millisecond)
	_, full = src.counts("")
	assert.Equal(t, 1, full, "periodic observation never scans stopped sessions")
	assert.Len(t, requestSnapshot(context.Background(), t, p).Tasks, 3)
	_, full = src.counts("")
	assert.Equal(t, 2, full, "REST refreshes a full snapshot after live observation")
}

func TestStoppedHostsRequireFreshFullCollection(t *testing.T) {
	src := newCollectionModeSource()
	p := New(src, Options{Interval: 10 * time.Millisecond})
	defer func() { p.Close(); p.Wait() }()
	_, _, keepObserving := p.Subscribe()
	require.Len(t, requestSnapshot(context.Background(), t, p).Tasks, 3)
	for _, name := range []string{"", "dev", "unused"} {
		_, full := src.counts(name)
		require.Equal(t, 1, full)
	}
	keepObserving()
	require.Eventually(t, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return len(p.looping) == 0
	}, time.Second, time.Millisecond)
	require.Len(t, requestSnapshot(context.Background(), t, p).Tasks, 3)
	for _, name := range []string{"", "dev", "unused"} {
		_, full := src.counts(name)
		assert.Equal(t, 2, full, "host %q must not reuse its stopped loop's result", name)
	}
}

type fullRevisionSource struct{ *revisionSource }

func (s fullRevisionSource) CollectHostSnapshot(ctx context.Context, name string) (agent.HostResult, []agent.Task) {
	return s.CollectHostLive(ctx, name)
}
func TestFullRequestCoalescesWithRevisionWakeAndInFlightLiveCollection(t *testing.T) {
	src := fullRevisionSource{&revisionSource{fakeSource: newFakeSource()}}
	p := New(src, Options{Interval: time.Hour})
	defer func() { p.Close(); p.Wait() }()
	_, _, keepObserving := p.Subscribe()
	defer keepObserving()
	src.awaitStart(t, "")
	src.revision.Add(1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	requestSnapshot(ctx, t, p)
	assert.Equal(t, 1, src.callCount(""), "full collection must wait for the running live script")
	src.answerChan("") <- hostAnswer{result: okHost(""), tasks: []agent.Task{{ID: "old"}}}
	src.answer(t, "", okHost(""), agent.Task{ID: "fresh", State: agent.StateStop})
	snapshot := requestSnapshot(context.Background(), t, p)
	require.Len(t, snapshot.Tasks, 1)
	assert.Equal(t, "fresh", snapshot.Tasks[0].ID)
	assert.Equal(t, 2, src.callCount(""))
}
