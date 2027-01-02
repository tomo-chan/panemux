package diagnostics

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

func TestStoreRecordsTrafficLatencyAndStalledTotals(t *testing.T) {
	store := NewStore(time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC))

	store.RecordTraffic("", ports.DiagnosticTerminalInput, 12, 40*time.Millisecond)
	store.RecordTraffic("", ports.DiagnosticTerminalInput, 8, 100*time.Millisecond)
	store.RecordTraffic("", ports.DiagnosticTerminalInput, 5, 101*time.Millisecond)
	store.RecordTraffic("builder", ports.DiagnosticObservation, 20, 250*time.Millisecond)

	snapshot := store.Snapshot()
	require.Len(t, snapshot.Hosts, 2)
	assert.Equal(t, "builder", snapshot.Hosts[0].Name)
	assert.Equal(t, "local", snapshot.Hosts[1].Name)

	local := snapshot.Hosts[1].Traffic[ports.DiagnosticTerminalInput]
	assert.Equal(t, uint64(25), local.Bytes)
	assert.Equal(t, uint64(3), local.Writes)
	assert.Equal(t, ports.DiagnosticLatencySeries{Count: 3, SumMS: 241, MaxMS: 101, LastMS: 101}, local.Blocked)
	assert.Equal(t, uint64(101), local.StalledMSTotal, "exactly 100 ms is not stalled; above it is")

	remote := snapshot.Hosts[0].Traffic[ports.DiagnosticObservation]
	assert.Equal(t, uint64(20), remote.Bytes)
	assert.Equal(t, uint64(1), remote.Writes)
	assert.Equal(t, uint64(250), remote.StalledMSTotal)
}

func TestStoreTrafficSnapshotIsSortedAndDetached(t *testing.T) {
	store := NewStore(time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC))
	store.RecordTraffic("zulu", ports.DiagnosticPreview, 1, time.Millisecond)
	store.RecordTraffic("alpha", ports.DiagnosticMessage, 2, 2*time.Millisecond)

	first := store.Snapshot()
	require.Len(t, first.Hosts, 2)
	assert.Equal(t, "alpha", first.Hosts[0].Name)
	assert.Equal(t, "zulu", first.Hosts[1].Name)

	traffic := first.Hosts[0].Traffic[ports.DiagnosticMessage]
	traffic.Bytes = 999
	first.Hosts[0].Traffic[ports.DiagnosticMessage] = traffic

	second := store.Snapshot()
	assert.Equal(t, uint64(2), second.Hosts[0].Traffic[ports.DiagnosticMessage].Bytes)
}

func TestStoreIgnoresInvalidTrafficKindAndOmitsUnmeasuredBlockedTime(t *testing.T) {
	store := NewStore(time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC))

	store.RecordTraffic("host", ports.DiagnosticTrafficKind("unexpected"), 10, time.Millisecond)
	store.RecordTraffic("host", ports.DiagnosticTerminalOutput, -3, ports.DiagnosticBlockedUnmeasured)

	snapshot := store.Snapshot()
	require.Len(t, snapshot.Hosts, 1)
	traffic := snapshot.Hosts[0].Traffic[ports.DiagnosticTerminalOutput]
	assert.Zero(t, traffic.Bytes)
	assert.Equal(t, uint64(1), traffic.Writes)
	assert.Zero(t, traffic.Blocked.Count, "negative blocked marks an unavailable measurement, not a zero-duration sample")
	assert.Zero(t, traffic.Blocked.SumMS)
	_, invalid := snapshot.Hosts[0].Traffic[ports.DiagnosticTrafficKind("unexpected")]
	assert.False(t, invalid)
}

func TestStoreCountsZeroBlockedAsAMeasuredSample(t *testing.T) {
	store := NewStore(time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC))

	store.RecordTraffic("host", ports.DiagnosticTerminalInput, 3, 0)

	traffic := store.Snapshot().Hosts[0].Traffic[ports.DiagnosticTerminalInput]
	assert.Equal(t, uint64(1), traffic.Blocked.Count)
	assert.Zero(t, traffic.Blocked.SumMS)
}
