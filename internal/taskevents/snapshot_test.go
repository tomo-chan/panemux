package taskevents

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/tasks"
)

func TestSnapshotSharesTheStreamsHostObservation(t *testing.T) {
	src := newFakeSource()
	p := New(src, Options{Interval: time.Hour})
	t.Cleanup(p.Close)
	_, _, cancel := p.Subscribe()
	defer cancel()
	done := make(chan tasks.Snapshot, 1)
	go func() { done <- p.Collect(context.Background()) }()
	src.answer(t, "", tasks.HostResult{Name: "", Status: tasks.HostOK},
		tasks.Task{ID: "stopped", State: tasks.StateStop})
	select {
	case snapshot := <-done:
		require.Len(t, snapshot.Tasks, 1)
		assert.Equal(t, "stopped", snapshot.Tasks[0].ID)
		assert.Equal(t, 1, src.callCount(""))
	case <-time.After(time.Second):
		t.Fatal("REST did not receive the shared observation")
	}
	assert.Len(t, p.Collect(context.Background()).Tasks, 1)
	assert.Equal(t, 1, src.callCount(""))
}

func TestSnapshotRequestStartsObservationAndCancellationReleasesIt(t *testing.T) {
	src := newFakeSource("slow")
	p := New(src, Options{Interval: time.Hour})
	t.Cleanup(p.Close)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan tasks.Snapshot, 1)
	go func() { done <- p.Collect(ctx) }()
	src.answer(t, "", tasks.HostResult{Status: tasks.HostOK})
	src.awaitStart(t, "slow")
	cancel()
	select {
	case snapshot := <-done:
		require.Len(t, snapshot.Hosts, 2)
		assert.Equal(t, tasks.HostOK, snapshot.Hosts[0].Status)
		assert.Equal(t, tasks.HostError, snapshot.Hosts[1].Status)
	case <-time.After(time.Second):
		t.Fatal("request cancellation did not release the snapshot reader")
	}
	src.answerChan("slow") <- hostAnswer{result: okHost("slow")}
	p.Close()
	p.Wait()
	assert.Empty(t, p.Collect(context.Background()).Tasks)
	p.Observe() // shutdown cannot start new observation
}
