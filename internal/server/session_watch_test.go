package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/session"
	"panemux/internal/taskevents"
)

// A pane appearing, changing state or going away is announced once each;
// looking again without a change announces nothing.
func TestWatchSessionStates_TouchesOnEveryChangeOnly(t *testing.T) {
	m := session.NewManager()
	touches := make(chan struct{}, 8)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		watchSessionStates(ctx, m, time.Millisecond, func() { touches <- struct{}{} })
		close(done)
	}()
	expectTouch := func(why string) {
		t.Helper()
		select {
		case <-touches:
		case <-time.After(5 * time.Second):
			t.Fatal(why)
		}
	}
	expectQuiet := func() {
		t.Helper()
		select {
		case <-touches:
			t.Fatal("touched without a change")
		case <-time.After(20 * time.Millisecond):
		}
	}

	expectQuiet()
	m.Add(newWSFakeSession("p1"))
	expectTouch("a new pane is a change")
	expectQuiet()
	require.NoError(t, m.Remove("p1"))
	expectTouch("a removed pane is a change")

	cancel()
	<-done
}

func TestSessionStates_ListsIDAndStateInOrder(t *testing.T) {
	m := session.NewManager()
	m.Add(newWSFakeSession("b"))
	m.Add(newWSFakeSession("a"))
	assert.Equal(t, "a\x00connected\nb\x00connected", sessionStates(m))
}

func TestServer_TouchSessionsReachesSubscribers(t *testing.T) {
	srv := New(testConfigWithToken(integrationToken), session.NewManager(), nil, nil, nil, emptyFS)
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })
	_, frames, cancel := srv.taskEvents.Subscribe()
	defer cancel()

	srv.touchSessions()

	// Startup may publish host or task frames first; only the touch is under test.
	deadline := time.After(5 * time.Second)
	for {
		select {
		case f := <-frames:
			if f.Type != taskevents.FrameTouch {
				continue
			}
			assert.Equal(t, taskevents.TopicSessions, f.Topic)
			return
		case <-deadline:
			t.Fatal("no touch frame")
		}
	}
}
