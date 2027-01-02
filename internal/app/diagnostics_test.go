package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

type collectionDiagnostics struct {
	hosts   []string
	elapsed []time.Duration
	mu      sync.Mutex
}

func (d *collectionDiagnostics) RecordCollection(host string, elapsed time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hosts = append(d.hosts, host)
	d.elapsed = append(d.elapsed, elapsed)
}

func (d *collectionDiagnostics) RecordTraffic(string, ports.DiagnosticTrafficKind, int, time.Duration) {
}
func (d *collectionDiagnostics) RecordPropagation(string, time.Duration)             {}
func (d *collectionDiagnostics) RecordTaskConflict(ports.DiagnosticTaskAction, bool) {}

func (d *collectionDiagnostics) collections() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.hosts...)
}

func TestDiagnosticsMeasureOnlyLogicalFullCollections(t *testing.T) {
	diagnostics := &collectionDiagnostics{}
	svc := newTestService(testOptions{
		Diagnostics: diagnostics,
		RunLocal: func(context.Context, string) ([]byte, error) {
			return minimalOutput("local-sess"), nil
		},
	})
	t.Cleanup(svc.Close)

	svc.CollectHostLive(context.Background(), "")
	assert.Empty(t, diagnostics.collections(), "a lightweight live collection is not a full-collection sample")

	svc.CollectHostSnapshot(context.Background(), "")
	require.Equal(t, []string{""}, diagnostics.collections())

	_, err := svc.FindTask(context.Background(), "local:claude:local-sess")
	require.NoError(t, err)
	require.Equal(t, []string{"", ""}, diagnostics.collections())

	_, _, err = svc.FindResumeTarget(context.Background(), "", "claude", "missing", "task-missing")
	require.NoError(t, err)
	require.Equal(t, []string{"", "", ""}, diagnostics.collections())

	svc.Collect(context.Background())
	require.Equal(t, []string{"", "", "", ""}, diagnostics.collections())
}

func TestDiagnosticsMeasureAnAgentObservationFallbackAsOneCollection(t *testing.T) {
	diagnostics := &collectionDiagnostics{}
	svc := newTestService(testOptions{
		Diagnostics: diagnostics,
		Observe: func(context.Context, string, bool) (HostResult, []Task, error) {
			return HostResult{}, nil, errors.New("agent observation unavailable")
		},
		RunLocal: func(context.Context, string) ([]byte, error) {
			return minimalOutput("local-sess"), nil
		},
	})
	t.Cleanup(svc.Close)

	result, _ := svc.CollectHostSnapshot(context.Background(), "")

	require.Equal(t, HostOK, result.Status)
	assert.Equal(t, []string{""}, diagnostics.collections(),
		"the failed agent observation and its exec fallback are one logical full collection")
}
