package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/app"
	"panemux/internal/diagnostics"
	"panemux/internal/ports"
	"panemux/internal/relay"
	"panemux/internal/session"
)

func TestGetDiagnosticsResponseShape(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())
	store := diagnostics.NewStore(time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC))
	h.diagnostics = store
	store.RecordTraffic("", ports.DiagnosticTerminalOutput, 128, 150*time.Millisecond)
	store.RecordCollection("", 40*time.Millisecond)
	store.RecordPropagation("", 4*time.Millisecond)
	store.RecordTaskConflict(ports.DiagnosticActionLaunch, true)
	h.SetDiagnosticsRelay(func() relay.DeliveryStatus {
		return relay.DeliveryStatus{ByDestination: map[string]relay.DestinationDeliveryStatus{
			"ssh:builder": {Pending: 2, OldestPendingFor: 1500 * time.Millisecond},
			"local":       {Pending: 1, OldestPendingFor: 500 * time.Millisecond},
		}}
	})

	rec := httptest.NewRecorder()
	setupRouterWithHandler(h).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/diagnostics", nil))

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	var got ports.DiagnosticsSnapshot
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC), got.StartedAt)
	require.Len(t, got.Hosts, 1)
	assert.Equal(t, "local", got.Hosts[0].Name)
	traffic := got.Hosts[0].Traffic[ports.DiagnosticTerminalOutput]
	assert.Equal(t, uint64(128), traffic.Bytes)
	assert.Equal(t, uint64(1), traffic.Writes)
	assert.Equal(t, uint64(150), traffic.Blocked.MaxMS)
	assert.Equal(t, uint64(150), traffic.StalledMSTotal)
	assert.Equal(t, uint64(1), got.Hosts[0].Collection.Count)
	assert.Equal(t, uint64(1), got.Hosts[0].Propagation.Count)
	assert.Equal(t, ports.DiagnosticTaskConflicts{Launch: 1, CLIMissing: 1}, got.TaskConflicts)
	require.Len(t, got.Relay.Destinations, 2)
	assert.Equal(t,
		ports.DiagnosticRelayDestination{Host: "builder", Pending: 2, OldestPendingAgeMS: 1500},
		got.Relay.Destinations[0])
	assert.Equal(t,
		ports.DiagnosticRelayDestination{Host: "local", Pending: 1, OldestPendingAgeMS: 500},
		got.Relay.Destinations[1])
}

func TestRelayDiagnosticsKeepsSSHHostNamedLocalDistinct(t *testing.T) {
	relayStatus := relay.DeliveryStatus{ByDestination: map[string]relay.DestinationDeliveryStatus{
		"local":     {Pending: 1},
		"ssh:local": {Pending: 2},
	}}

	got := relayDiagnostics(relayStatus)

	require.Len(t, got.Destinations, 2)
	assert.Equal(t, "local", got.Destinations[0].Host)
	assert.Equal(t, "ssh:local", got.Destinations[1].Host)
}

func TestRelayDiagnosticsClampsNegativeAge(t *testing.T) {
	relayStatus := relay.DeliveryStatus{ByDestination: map[string]relay.DestinationDeliveryStatus{
		"ssh:builder": {Pending: 1, OldestPendingFor: -time.Millisecond},
	}}

	got := relayDiagnostics(relayStatus)

	require.Len(t, got.Destinations, 1)
	assert.Zero(t, got.Destinations[0].OldestPendingAgeMS)
}

func TestGetDiagnosticsWithoutRelayReportsEmptyDestinations(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())

	rec := httptest.NewRecorder()
	setupRouterWithHandler(h).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/diagnostics", nil))

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got ports.DiagnosticsSnapshot
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.NotNil(t, got.Hosts)
	assert.NotNil(t, got.Relay.Destinations)
	assert.Empty(t, got.Relay.Destinations)
}

func TestTaskActionConflictsAreCountedOncePerStateCheckRefusal(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())

	conflict := httptest.NewRecorder()
	h.writeTaskLaunchError(conflict, &app.LaunchError{Code: "tmux-exists"}, ports.DiagnosticActionLaunch)
	require.Equal(t, http.StatusConflict, conflict.Code)
	cliMissing := httptest.NewRecorder()
	h.writeTaskLaunchError(cliMissing, &app.LaunchError{Code: "no-claude"}, ports.DiagnosticActionResume)
	require.Equal(t, http.StatusConflict, cliMissing.Code)
	notConflict := httptest.NewRecorder()
	h.writeTaskLaunchError(notConflict, assert.AnError, ports.DiagnosticActionLaunch)
	require.Equal(t, http.StatusBadGateway, notConflict.Code)

	snapshot := h.diagnostics.Snapshot()
	assert.Equal(t, uint64(1), snapshot.TaskConflicts.Launch)
	assert.Equal(t, uint64(1), snapshot.TaskConflicts.Resume)
	assert.Equal(t, uint64(1), snapshot.TaskConflicts.CLIMissing)
}

func TestPostTaskAttachStateConflictIsCounted(t *testing.T) {
	e := newAttachEnv(t, attachLocal())

	rec := e.post(t, "local:claude:outside")
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	snapshot := e.h.diagnostics.Snapshot()
	assert.Equal(t, uint64(1), snapshot.TaskConflicts.Attach)
	assert.Zero(t, snapshot.TaskConflicts.CLIMissing)
}

func TestAttachFullCollectionIsMeasured(t *testing.T) {
	e := newAttachEnv(t, attachLocal())

	rec := e.post(t, "local:claude:in-tmux")
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	snapshot := e.h.diagnostics.Snapshot()
	require.Len(t, snapshot.Hosts, 1, "POST /api/tasks/attach performs a full host collection")
	require.Equal(t, uint64(1), snapshot.Hosts[0].Collection.Count)
}

func TestLaunchExecutionErrorCodesAreNotStateCheckConflicts(t *testing.T) {
	h, _ := newLaunchHandler(t, &launchHost{})
	assert.False(t, stateCheckConflict(assert.AnError))
	for _, code := range []string{
		app.RefusedTmuxFailed,
		app.RefusedPromptFile,
		app.RefusedShellNoHandover,
		app.RefusedUnsupported,
	} {
		rec := httptest.NewRecorder()
		h.writeTaskLaunchError(rec, &app.LaunchError{Code: code}, ports.DiagnosticActionLaunch)
		require.Equal(t, http.StatusConflict, rec.Code, code)
	}

	assert.Zero(t, h.diagnostics.Snapshot().TaskConflicts.Launch)
}

func TestLaunchExecutionFailureIsNotAStateCheckConflict(t *testing.T) {
	host := &launchHost{answer: "::panemux-launch error tmux-failed\n"}
	h, _ := newLaunchHandler(t, host)

	rec := postJSON(t, h, "/api/tasks", `{"host":"","agent":"claude","cwd":"/w","prompt":"go"}`, nil)
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	assert.Zero(t, h.diagnostics.Snapshot().TaskConflicts.Launch,
		"tmux-failed is an execution failure, not a state-check refusal")
}
