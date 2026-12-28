package agmsg

import (
	"context"
	"github.com/stretchr/testify/require"
	"panemux/internal/board"
	"panemux/internal/host"
	"panemux/internal/hosttools"
	"testing"
	"time"
)

//efficacy:exempt pause fixture updated to emit probeMarker after missing-marker errors were enforced
func TestClientPauseRefusesEveryOperationAndInvalidatesAbsence(t *testing.T) {
	gate := &hosttools.CallGate{}
	revision := uint64(0)
	runner := &fakeVersionExecutor{out: []byte(probeMarker + "\nno")}
	c := NewClient(ClientConfig{HostID: "local", Path: "/tmp/sample-agmsg", Runner: runner,
		BeginCall: func() (func(), error) { return gate.Begin(hosttools.AgmsgTool, host.Local) },
		Revision:  func() uint64 { return revision },
	})
	_, err := c.Since(context.Background(), "team", "", 5)
	require.ErrorIs(t, err, board.ErrMessagesUnavailable)
	require.True(t, c.absent)
	resume, err := gate.Pause(context.Background(), hosttools.AgmsgTool, host.Local)
	require.NoError(t, err)
	_, err = c.Since(context.Background(), "team", "", 5)
	require.ErrorIs(t, err, hosttools.ErrUpdating)
	err = c.Send(context.Background(), "team", "from", "to", "body")
	require.ErrorIs(t, err, hosttools.ErrUpdating)
	resume()
	revision++
	client, release, err := c.LeaseMessages()
	require.NoError(t, err)
	require.NotNil(t, client)
	require.False(t, c.absent)
	release()
}

func TestAdmittedBoardOperationsDrainWithoutNestedAdmission(t *testing.T) {
	gate := &hosttools.CallGate{}
	c := NewClient(ClientConfig{HostID: "local", Path: "/tmp/sample-agmsg",
		Runner:    &fakeVersionExecutor{out: []byte("no")},
		BeginCall: func() (func(), error) { return gate.Begin(hosttools.AgmsgTool, host.Local) }})
	c.absent = true
	c.absentRetryAt = time.Now().Add(time.Minute)
	messages, release, err := c.LeaseMessages()
	require.NoError(t, err)
	paused := make(chan func(), 1)
	go func() {
		resume, pauseErr := gate.Pause(context.Background(), hosttools.AgmsgTool, host.Local)
		if pauseErr == nil {
			paused <- resume
		}
	}()
	require.Eventually(t, func() bool { return gate.Updating(hosttools.AgmsgTool, host.Local) },
		time.Second, time.Millisecond)
	_, _, err = c.LeaseMessages()
	require.ErrorIs(t, err, hosttools.ErrUpdating)
	rows, err := messages.Since(context.Background(), "team", "", 10)
	require.ErrorIs(t, err, board.ErrMessagesUnavailable)
	require.Empty(t, rows)
	err = messages.Send(context.Background(), "team", "from", "to", "body")
	require.ErrorContains(t, err, "not installed")
	select {
	case <-paused:
		t.Fatal("update began before leases drained")
	default:
	}
	release()
	select {
	case resume := <-paused:
		resume()
	case <-time.After(time.Second):
		t.Fatal("update did not drain")
	}
}

func TestClientDefaultsUseTheDocumentedRetryPolicy(t *testing.T) {
	client := NewClient(ClientConfig{HostID: "local"})
	require.Equal(t, DefaultPath, client.path)
	require.NotNil(t, client.now)
	require.Equal(t, DefaultAbsentRetryAfter, client.absentRetryAfter)
}
