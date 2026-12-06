package taskevents

import (
	"context"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/tasks"
	"sync"
	"testing"
	"time"
)

type collectionModeSource struct {
	live, full map[string]int
	board      []string
	mu         sync.Mutex
}

func newCollectionModeSource() *collectionModeSource {
	return &collectionModeSource{live: map[string]int{}, full: map[string]int{}, board: []string{"dev"}}
}
func (s *collectionModeSource) Hosts() []string { return []string{"dev", "unused"} }
func (s *collectionModeSource) BoardHosts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.board...)
}
func (s *collectionModeSource) CollectHostLive(_ context.Context, name string) (tasks.HostResult, []tasks.Task) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live[name]++
	return okHost(name), nil
}
func (s *collectionModeSource) CollectHostSnapshotDeferred(
	_ context.Context, name string,
) (tasks.HostResult, []tasks.Task, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.full[name]++
	return okHost(name), []tasks.Task{{ID: name + ":stopped", Host: name, State: tasks.StateStop}}, nil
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
func TestBoardKeepAliveOnlyObservesReferencedHosts(t *testing.T) {
	src := newCollectionModeSource()
	p := New(src, Options{Interval: 10 * time.Millisecond})
	defer func() { p.Close(); p.Wait() }()
	p.Observe()
	require.Eventually(t, func() bool { live, _ := src.counts("dev"); return live >= 2 }, time.Second, time.Millisecond)
	live, full := src.counts("unused")
	assert.Zero(t, live)
	assert.Zero(t, full)
	live, _ = src.counts("")
	assert.Zero(t, live, "no local Board pane exists")
	src.mu.Lock()
	src.board = []string{"unused"}
	src.mu.Unlock()
	require.Eventually(t, func() bool { live, _ := src.counts("unused"); return live >= 1 }, time.Second, time.Millisecond)
	_, _, cancel := p.Subscribe()
	require.Eventually(t, func() bool { live, _ := src.counts(""); return live >= 1 }, time.Second, time.Millisecond)
	cancel()
}

type fullRevisionSource struct{ *revisionSource }

func (s fullRevisionSource) CollectHostSnapshotDeferred(
	ctx context.Context, name string,
) (tasks.HostResult, []tasks.Task, func()) {
	result, list := s.CollectHostLive(ctx, name)
	return result, list, nil
}
func TestFullRequestCoalescesWithRevisionWakeAndInFlightLiveCollection(t *testing.T) {
	src := fullRevisionSource{&revisionSource{fakeSource: newFakeSource()}}
	p := New(src, Options{Interval: time.Hour})
	defer func() { p.Close(); p.Wait() }()
	p.Observe()
	src.awaitStart(t, "")
	src.revision.Add(1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	requestSnapshot(ctx, t, p)
	assert.Equal(t, 1, src.callCount(""), "full collection must wait for the running live script")
	src.answerChan("") <- hostAnswer{result: okHost(""), tasks: []tasks.Task{{ID: "old"}}}
	src.answer(t, "", okHost(""), tasks.Task{ID: "fresh", State: tasks.StateStop})
	snapshot := requestSnapshot(context.Background(), t, p)
	require.Len(t, snapshot.Tasks, 1)
	assert.Equal(t, "fresh", snapshot.Tasks[0].ID)
	assert.Equal(t, 2, src.callCount(""))
}
