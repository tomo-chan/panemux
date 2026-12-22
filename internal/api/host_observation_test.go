package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/fileops"
	"panemux/internal/session"
	"panemux/internal/taskevents"
	"panemux/internal/tasks"
)

func TestAcceptHostResultOrdersOutcomesByCollectionStart(t *testing.T) {
	ok := tasks.HostResult{Status: tasks.HostOK}
	failed := tasks.HostResult{Status: tasks.HostError}
	for _, tc := range []struct {
		name          string
		newer, older  tasks.HostResult
		olderAccepted bool
	}{
		{name: "an older success after a newer failure is stale", newer: failed, older: ok},
		{name: "an older failure after a newer success is stale", newer: ok, older: failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHandler(defaultTestConfig(), session.NewManager())
			t.Cleanup(h.Close)
			older, newer := h.beginHostCollection(), h.beginHostCollection()
			require.True(t, h.acceptHostResult(newer, tc.newer))
			assert.Equal(t, tc.olderAccepted, h.acceptHostResult(older, tc.older))
		})
	}

	t.Run("the same generation replaces the previous outcome", func(t *testing.T) {
		h := NewHandler(defaultTestConfig(), session.NewManager())
		t.Cleanup(h.Close)
		generation := h.beginHostCollection()
		require.True(t, h.acceptHostResult(generation, ok))
		assert.True(t, h.acceptHostResult(generation, failed))
	})

	t.Run("a host that is no longer configured is dropped", func(t *testing.T) {
		h := NewHandler(defaultTestConfig(), session.NewManager())
		t.Cleanup(h.Close)
		assert.False(t, h.acceptHostResult(h.beginHostCollection(),
			tasks.HostResult{Name: "never-configured", Status: tasks.HostOK}))
	})
}

func TestHostObserverReceivesAcceptedResultsAndConnectionInvalidation(t *testing.T) {
	h := NewHandler(defaultTestConfig(), session.NewManager())
	t.Cleanup(h.Close)
	h.SetTaskService(composedTaskService(tasks.Options{}, nil, func(context.Context, string) ([]byte, error) {
		return taskCollection("sample", ""), nil
	}, nil))
	observed := make(chan tasks.HostResult, 2)
	h.SetHostObserver(func(result tasks.HostResult) { observed <- result })
	source := h.TaskEventSource().(taskevents.DeferredSource)
	_, _, stale := source.CollectHostLiveDeferred(context.Background(), "")
	h.cfgMu.Lock()
	h.invalidateObservedConnections([]string{""})
	h.cfgMu.Unlock()
	assert.Equal(t, tasks.HostConnecting, (<-observed).Status)
	stale()
	assert.Empty(t, observed, "an invalidated collection must not reach the observer")
	_, _, accepted := source.CollectHostLiveDeferred(context.Background(), "")
	assert.Empty(t, observed, "a live result waits for the publisher to accept it")
	accepted()
	assert.Equal(t, tasks.HostOK, (<-observed).Status)
}

// Saving a connection invalidates in-flight results for the hosts whose
// connection changed, and only those; a save that fails changes nothing.
func TestConnectionSaveInvalidatesOnlyChangedHosts(t *testing.T) {
	t.Run("changed host only", func(t *testing.T) {
		e := newSSHConnectionsEnv(t, "Host secret\n HostName secret.invalid\n")
		t.Cleanup(e.h.Close)
		inFlight := e.h.beginHostCollection()
		require.Equal(t, http.StatusOK, e.do(t, http.MethodPut, sshConnectionsPath+"/secret", `{"host":"new.invalid"}`).Code)
		assert.False(t, e.h.acceptHostResult(inFlight, tasks.HostResult{Name: "secret", Status: tasks.HostOK}),
			"a result collected over the old target must not be accepted")
		assert.True(t, e.h.acceptHostResult(inFlight, tasks.HostResult{Name: "used", Status: tasks.HostOK}),
			"another host's in-flight result is unaffected")
	})
	t.Run("failed save", func(t *testing.T) {
		e := newSSHConnectionsEnv(t, "Host secret\n HostName secret.invalid\n")
		t.Cleanup(e.h.Close)
		inFlight := e.h.beginHostCollection()
		fileops.SetOpsForTest(t, (&fileops.Spy{RenameErr: errors.New("disk full")}).Ops())
		require.Equal(t, http.StatusInternalServerError,
			e.do(t, http.MethodPut, sshConnectionsPath+"/secret", `{"host":"new.invalid"}`).Code)
		assert.True(t, e.h.acceptHostResult(inFlight, tasks.HostResult{Name: "secret", Status: tasks.HostOK}))
	})
}
