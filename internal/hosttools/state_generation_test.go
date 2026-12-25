package hosttools

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"panemux/internal/host"
)

type mutableStateTool struct {
	state        State
	installState State
	mu           sync.Mutex
}

func (f *mutableStateTool) Check(context.Context, host.Host) State {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

func (f *mutableStateTool) Install(context.Context, host.Host) (State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.installState, nil
}

func (f *mutableStateTool) setState(state State) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state = state
}

func receiveState(t *testing.T, ch <-chan State) State {
	t.Helper()
	select {
	case state := <-ch:
		return state
	case <-time.After(5 * time.Second):
		t.Fatal("operation did not finish")
		return State{}
	}
}

func TestProbeResultSupersededByInstallerIsNotRetained(t *testing.T) {
	tool := &mutableStateTool{state: State{Status: Missing}, installState: State{Status: Installed, Version: "1.2.0"}}
	checkBlocked := make(chan struct{})
	releaseCheck := make(chan struct{})
	var autoCalls atomic.Int32
	s := New(Options{
		Tools: map[ID]Tool{AgmsgTool: tool},
		GlobalAuto: map[ID]func() bool{AgmsgTool: func() bool {
			if autoCalls.Add(1) == 1 {
				close(checkBlocked)
				<-releaseCheck
			}
			return false
		}},
	})
	defer s.Close()

	checkDone := make(chan State, 1)
	go func() {
		got, err := s.Check(context.Background(), AgmsgTool, host.Local)
		require.NoError(t, err)
		checkDone <- got
	}()
	<-checkBlocked

	installDone := make(chan State, 1)
	go func() {
		got, err := s.Install(context.Background(), AgmsgTool, host.Local)
		require.NoError(t, err)
		installDone <- got
	}()
	require.Equal(t, Installed, receiveState(t, installDone).Status)
	close(releaseCheck)
	require.Equal(t, Missing, receiveState(t, checkDone).Status, "the caller still receives its own probe answer")

	known, _, ok := s.KnownState(AgmsgTool, host.Local)
	require.True(t, ok)
	require.Equal(t, Installed, known.Status, "the older probe must not overwrite the completed installation")
}

func TestRefreshGlobalAutoDoesNotOverwriteNewerState(t *testing.T) {
	tool := &mutableStateTool{state: State{Status: Missing}}
	refreshBlocked := make(chan struct{})
	releaseRefresh := make(chan struct{})
	var autoCalls atomic.Int32
	s := New(Options{
		Tools: map[ID]Tool{AgmsgTool: tool},
		GlobalAuto: map[ID]func() bool{AgmsgTool: func() bool {
			switch autoCalls.Add(1) {
			case 1:
				return false
			case 2:
				close(refreshBlocked)
				<-releaseRefresh
			}
			return true
		}},
	})
	defer s.Close()
	_, err := s.Check(context.Background(), AgmsgTool, host.Local)
	require.NoError(t, err)

	refreshDone := make(chan struct{})
	go func() {
		s.RefreshGlobalAuto(AgmsgTool)
		close(refreshDone)
	}()
	<-refreshBlocked

	tool.setState(State{Status: Installed, Version: "1.2.0"})
	got, err := s.Check(context.Background(), AgmsgTool, host.Local)
	require.NoError(t, err)
	require.Equal(t, Installed, got.Status)
	close(releaseRefresh)
	select {
	case <-refreshDone:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not finish")
	}

	known, _, ok := s.KnownState(AgmsgTool, host.Local)
	require.True(t, ok)
	require.Equal(t, Installed, known.Status, "the refresh copied the older answer and must not restore it")
}

func TestForgetHostRetiresInFlightAnswer(t *testing.T) {
	tool := &mutableStateTool{state: State{Status: Installed, Version: "old"}}
	checkBlocked := make(chan struct{})
	releaseCheck := make(chan struct{})
	var autoCalls atomic.Int32
	hosts := []string{"gpu-box"}
	s := New(Options{
		Hosts: func() []string { return hosts },
		Tools: map[ID]Tool{AgmsgTool: tool},
		GlobalAuto: map[ID]func() bool{AgmsgTool: func() bool {
			if autoCalls.Add(1) == 1 {
				close(checkBlocked)
				<-releaseCheck
			}
			return false
		}},
	})
	defer s.Close()

	checkDone := make(chan State, 1)
	go func() {
		got, err := s.Check(context.Background(), AgmsgTool, "gpu-box")
		require.NoError(t, err)
		checkDone <- got
	}()
	<-checkBlocked
	s.ForgetHost("gpu-box")
	require.Equal(t, uint64(1), s.HostIdentityRevision("gpu-box"))
	close(releaseCheck)
	require.Equal(t, Installed, receiveState(t, checkDone).Status)

	_, _, ok := s.KnownState(AgmsgTool, "gpu-box")
	require.False(t, ok, "the old identity's answer must not recreate the forgotten cache entry")
}
