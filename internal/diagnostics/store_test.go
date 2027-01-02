package diagnostics

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

func TestStoreRecordsCollectionPropagationAndConflicts(t *testing.T) {
	store := NewStore(time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC))

	store.RecordCollection("", 30*time.Millisecond)
	store.RecordCollection("", 70*time.Millisecond)
	store.RecordPropagation("", 3*time.Millisecond)
	store.RecordTaskConflict(ports.DiagnosticActionLaunch, true)
	store.RecordTaskConflict(ports.DiagnosticActionResume, false)
	store.RecordTaskConflict(ports.DiagnosticActionAttach, false)

	snapshot := store.Snapshot()
	require.Len(t, snapshot.Hosts, 1)
	host := snapshot.Hosts[0]
	assert.Equal(t, "local", host.Name)
	assert.Equal(t, ports.DiagnosticLatencySeries{Count: 2, SumMS: 100, MaxMS: 70, LastMS: 70}, host.Collection)
	assert.Equal(t, ports.DiagnosticLatencySeries{Count: 1, SumMS: 3, MaxMS: 3, LastMS: 3}, host.Propagation)
	assert.Equal(t, ports.DiagnosticTaskConflicts{Launch: 1, Resume: 1, Attach: 1, CLIMissing: 1}, snapshot.TaskConflicts)
}

func TestStoreSnapshotIsSortedAndDetached(t *testing.T) {
	store := NewStore(time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC))
	store.RecordCollection("zulu", time.Millisecond)
	store.RecordCollection("alpha", 2*time.Millisecond)

	first := store.Snapshot()
	require.Len(t, first.Hosts, 2)
	assert.Equal(t, "alpha", first.Hosts[0].Name)
	assert.Equal(t, "zulu", first.Hosts[1].Name)

	first.Hosts[0].Collection.Count = 999

	second := store.Snapshot()
	assert.Equal(t, uint64(1), second.Hosts[0].Collection.Count)
	assert.Equal(t, time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC), second.StartedAt)
}

func TestStoreIgnoresInvalidActionAndClampsNegativeLatency(t *testing.T) {
	store := NewStore(time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC))

	store.RecordCollection("host", -time.Millisecond)
	store.RecordTaskConflict(ports.DiagnosticTaskAction("unexpected"), true)

	snapshot := store.Snapshot()
	require.Len(t, snapshot.Hosts, 1)
	assert.Equal(t, ports.DiagnosticLatencySeries{Count: 1}, snapshot.Hosts[0].Collection)
	assert.Zero(t, snapshot.TaskConflicts.CLIMissing)
}

func TestStoreKeepsPanemuxHostAndSSHHostNamedLocalDistinct(t *testing.T) {
	store := NewStore(time.Now())

	store.RecordCollection("", 10*time.Millisecond)
	store.RecordCollection("local", 20*time.Millisecond)

	snapshot := store.Snapshot()
	require.Len(t, snapshot.Hosts, 2,
		"the empty panemux host and an ssh_connections key named local are different hosts")
	assert.Equal(t, "local", snapshot.Hosts[0].Name)
	assert.Equal(t, uint64(10), snapshot.Hosts[0].Collection.SumMS)
	assert.Equal(t, "ssh:local", snapshot.Hosts[1].Name)
	assert.Equal(t, uint64(20), snapshot.Hosts[1].Collection.SumMS)
}
