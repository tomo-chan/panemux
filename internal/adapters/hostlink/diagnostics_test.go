package hostlink

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
)

type hostlinkDiagnosticRecord struct {
	host    string
	kind    ports.DiagnosticTrafficKind
	bytes   int
	blocked time.Duration
}

type hostlinkDiagnostics struct {
	records []hostlinkDiagnosticRecord
}

func (r *hostlinkDiagnostics) RecordTraffic(
	host string, kind ports.DiagnosticTrafficKind, bytes int, blocked time.Duration,
) {
	r.records = append(r.records, hostlinkDiagnosticRecord{host: host, kind: kind, bytes: bytes, blocked: blocked})
}
func (r *hostlinkDiagnostics) RecordCollection(string, time.Duration)              {}
func (r *hostlinkDiagnostics) RecordPropagation(string, time.Duration)             {}
func (r *hostlinkDiagnostics) RecordTaskConflict(ports.DiagnosticTaskAction, bool) {}

func TestCollectionScriptExecutionRecordsObservationTraffic(t *testing.T) {
	conn := &probeTestConn{output: []byte("out")}
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"builder"} },
		Dial:  func(string) (hostexec.Conn, error) { return conn, nil },
	})
	defer pool.Close()
	recorder := &hostlinkDiagnostics{}
	observer := New(Options{
		Execution: pool, Registrations: agent.Registrations(), Diagnostics: recorder,
	})
	defer observer.Close()

	out, err := observer.runHostScript(context.Background(), "builder", "script", "test collection")
	require.NoError(t, err)
	assert.Equal(t, []byte("out"), out)

	require.Len(t, recorder.records, 1)
	got := recorder.records[0]
	assert.Equal(t, "builder", got.host)
	assert.Equal(t, ports.DiagnosticObservation, got.kind)
	assert.Equal(t, len("script")+len("out"), got.bytes)
	assert.Equal(t, ports.DiagnosticBlockedUnmeasured, got.blocked)
}

func TestCollectionExecutionTimeIsNotTransportBlockedTime(t *testing.T) {
	pool := hostexec.New(hostexec.Options{RunLocal: func(context.Context, string) ([]byte, error) {
		time.Sleep(150 * time.Millisecond)
		return []byte("out"), nil
	}})
	defer pool.Close()
	recorder := &hostlinkDiagnostics{}
	observer := New(Options{Execution: pool, Registrations: agent.Registrations(), Diagnostics: recorder})
	defer observer.Close()

	_, err := observer.runHostScript(context.Background(), "", "script", "test collection")
	require.NoError(t, err)
	require.Len(t, recorder.records, 1)
	assert.Less(t, recorder.records[0].blocked, 100*time.Millisecond,
		"collection execution after the input was accepted is not write blockage")
}
