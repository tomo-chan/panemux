package taskevents

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	domainagent "panemux/internal/domain/agent"
)

type immediateSource struct{ *fakeSource }

func (s immediateSource) CollectHostLive(_ context.Context, name string) (domainagent.HostResult, []domainagent.Task) {
	return okHost(name), nil
}

type revisionSource struct {
	*fakeSource
	revision atomic.Uint64
}

func (s *revisionSource) ObservationRevision(string) uint64 { return s.revision.Load() }

func requestSnapshot(ctx context.Context, t *testing.T, p *Publisher) domainagent.Snapshot {
	t.Helper()
	done := make(chan domainagent.Snapshot, 1)
	go func() { done <- p.Collect(ctx) }()
	select {
	case snapshot := <-done:
		return snapshot
	case <-time.After(time.Second):
		t.Fatal("snapshot request did not finish")
		return domainagent.Snapshot{}
	}
}

func TestSnapshotRejectsInvalidatedInFlightObservationAndRefreshesWithoutOverlap(t *testing.T) {
	src := &revisionSource{fakeSource: newFakeSource()}
	p := New(src, Options{Interval: time.Hour})
	t.Cleanup(p.Close)
	p.Observe()
	src.awaitStart(t, "")
	src.revision.Add(1) // a launch, reconnect, or config edit invalidated this host
	done := make(chan domainagent.Snapshot, 1)
	go func() { done <- p.Collect(context.Background()) }()
	assert.Equal(t, 1, src.callCount(""), "an in-flight host must never be joined by a second collector")
	src.answerChan("") <- hostAnswer{result: okHost(""), tasks: []domainagent.Task{{ID: "stale"}}}
	src.answer(t, "", okHost(""), domainagent.Task{ID: "fresh"})
	select {
	case snapshot := <-done:
		require.Len(t, snapshot.Tasks, 1)
		assert.Equal(t, "fresh", snapshot.Tasks[0].ID)
		assert.Equal(t, 2, src.callCount(""))
	case <-time.After(time.Second):
		t.Fatal("invalidating a host did not wake its existing observer")
	}
}

func TestSnapshotCoalescesInvalidationsBeforeTheFirstObservationFinishes(t *testing.T) {
	src := &revisionSource{fakeSource: newFakeSource()}
	src.revision.Store(1)
	p := New(src, Options{Interval: time.Hour})
	t.Cleanup(p.Close)
	p.Observe()
	src.awaitStart(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, revision := range []uint64{2, 3} {
		src.revision.Store(revision)
		requestSnapshot(ctx, t, p)
	}
	src.answerChan("") <- hostAnswer{result: okHost(""), tasks: []domainagent.Task{{ID: "stale"}}}
	src.answer(t, "", okHost(""), domainagent.Task{ID: "fresh"})
	snapshot := requestSnapshot(context.Background(), t, p)
	require.Len(t, snapshot.Tasks, 1)
	assert.Equal(t, "fresh", snapshot.Tasks[0].ID)
	assert.Equal(t, 2, src.callCount(""))
}

func TestSnapshotCancellationBeforeAnyHostAnswers(t *testing.T) {
	src := newFakeSource()
	p := New(src, Options{Interval: time.Hour})
	t.Cleanup(p.Close)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan domainagent.Snapshot, 1)
	go func() { done <- p.Collect(ctx) }()
	src.awaitStart(t, "")
	cancel()
	select {
	case snapshot := <-done:
		require.Len(t, snapshot.Hosts, 1)
		assert.Equal(t, domainagent.HostError, snapshot.Hosts[0].Status)
	case <-time.After(time.Second):
		t.Fatal("snapshot did not stop waiting for an unanswered host")
	}
	src.answerChan("") <- hostAnswer{result: okHost("")}
}

func TestSnapshotStopsObservationAfterItsLastReaderLeaves(t *testing.T) {
	src := immediateSource{newFakeSource()}
	p := New(src, Options{Interval: time.Hour})
	t.Cleanup(func() { p.Close(); p.Wait() })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.Len(t, requestSnapshot(ctx, t, p).Hosts, 1)
	snapshot, _, unsubscribe := p.Subscribe()
	defer unsubscribe()
	require.Len(t, snapshot.Hosts, 1)
	assert.Equal(t, HostPending, snapshot.Hosts[0].Status, "a new consumer must restart the stopped observer")
}

func TestBoardKeepsObservationActiveAfterRestAndStreamReadersLeave(t *testing.T) {
	src := immediateSource{newFakeSource()}
	p := New(src, Options{Interval: time.Hour})
	t.Cleanup(func() { p.Close(); p.Wait() })
	p.Observe()
	p.Observe() // process startup may request the same lifetime observation twice
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.Len(t, requestSnapshot(ctx, t, p).Hosts, 1)
	_, _, unsubscribe := p.Subscribe()
	unsubscribe()
	snapshot, _, next := p.Subscribe()
	defer next()
	require.Len(t, snapshot.Hosts, 1)
	assert.Equal(t, domainagent.HostOK, snapshot.Hosts[0].Status, "Board keeps the same observation active")
}

func TestSnapshotSynchronizesAddedAndRemovedHostsBeforeReturning(t *testing.T) {
	src := immediateSource{newFakeSource()}
	p := New(src, Options{Interval: time.Hour})
	t.Cleanup(func() { p.Close(); p.Wait() })
	p.Observe()
	require.Len(t, requestSnapshot(context.Background(), t, p).Hosts, 1)
	src.setHosts("new")
	snapshot := requestSnapshot(context.Background(), t, p)
	require.Len(t, snapshot.Hosts, 2)
	assert.Equal(t, "new", snapshot.Hosts[1].Name)
	src.setHosts()
	require.Len(t, requestSnapshot(context.Background(), t, p).Hosts, 1)
}

func TestSnapshotSharesTheStreamsHostObservation(t *testing.T) {
	src := newFakeSource()
	p := New(src, Options{Interval: time.Hour})
	t.Cleanup(p.Close)
	_, _, cancel := p.Subscribe()
	defer cancel()
	done := make(chan domainagent.Snapshot, 1)
	go func() { done <- p.Collect(context.Background()) }()
	src.answer(t, "", domainagent.HostResult{Name: "", Status: domainagent.HostOK},
		domainagent.Task{ID: "stopped", State: domainagent.StateStop})
	select {
	case snapshot := <-done:
		require.Len(t, snapshot.Tasks, 1)
		assert.Equal(t, "stopped", snapshot.Tasks[0].ID)
		assert.Equal(t, 1, src.callCount(""))
	case <-time.After(time.Second):
		t.Fatal("REST did not receive the shared observation")
	}
	assert.Len(t, requestSnapshot(context.Background(), t, p).Tasks, 1)
	assert.Equal(t, 1, src.callCount(""))
}

func TestSnapshotRequestStartsObservationAndCancellationReleasesIt(t *testing.T) {
	src := newFakeSource("slow")
	p := New(src, Options{Interval: time.Hour})
	t.Cleanup(p.Close)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan domainagent.Snapshot, 1)
	go func() { done <- p.Collect(ctx) }()
	src.awaitStart(t, "")
	_, frames, unsubscribe := p.Subscribe()
	src.answerChan("") <- hostAnswer{result: domainagent.HostResult{Status: domainagent.HostOK}}
	completed := nextFrame(t, frames)
	require.NotNil(t, completed.Host)
	require.Equal(t, domainagent.HostOK, completed.Host.Status)
	unsubscribe()
	src.awaitStart(t, "slow")
	cancel()
	select {
	case snapshot := <-done:
		require.Len(t, snapshot.Hosts, 2)
		assert.Equal(t, domainagent.HostOK, snapshot.Hosts[0].Status)
		assert.Equal(t, domainagent.HostError, snapshot.Hosts[1].Status)
	case <-time.After(time.Second):
		t.Fatal("request cancellation did not release the snapshot reader")
	}
	src.answerChan("slow") <- hostAnswer{result: okHost("slow")}
	p.Close()
	p.Wait()
	assert.Empty(t, requestSnapshot(context.Background(), t, p).Tasks)
	p.Observe() // shutdown cannot start new observation
}
