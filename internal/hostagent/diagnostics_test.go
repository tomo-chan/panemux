package hostagent

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
	"panemux/internal/hostagent/hostagentpb"
	"panemux/internal/ports"
	"panemux/internal/relay"
)

type hostagentDiagnosticRecord struct {
	host    string
	kind    ports.DiagnosticTrafficKind
	bytes   int
	blocked time.Duration
}

type hostagentDiagnostics struct {
	records []hostagentDiagnosticRecord
}

func (r *hostagentDiagnostics) RecordTraffic(
	host string, kind ports.DiagnosticTrafficKind, bytes int, blocked time.Duration,
) {
	r.records = append(r.records, hostagentDiagnosticRecord{host: host, kind: kind, bytes: bytes, blocked: blocked})
}
func (r *hostagentDiagnostics) RecordCollection(string, time.Duration)              {}
func (r *hostagentDiagnostics) RecordPropagation(string, time.Duration)             {}
func (r *hostagentDiagnostics) RecordTaskConflict(ports.DiagnosticTaskAction, bool) {}

func TestObserveRecordsTheTransportSnapshotPayload(t *testing.T) {
	observation := staticObservation{result: domainagent.HostResult{Status: domainagent.HostOK}}
	server := NewServer(ServerOptions{Collect: func(context.Context, bool) domainagent.Observation {
		return observation
	}, Interval: time.Hour})
	address, _ := serveGRPCTestServer(t, server)
	recorder := &hostagentDiagnostics{}
	client := NewClient(fixedStartTool(), dialTCPTestServer(address), recorder)
	defer client.Close()

	_, _, err := client.Observe(context.Background(), "remote", false)
	require.NoError(t, err)

	require.NotEmpty(t, recorder.records)
	got := recorder.records[len(recorder.records)-1]
	assert.Equal(t, "remote", got.host)
	assert.Equal(t, ports.DiagnosticObservation, got.kind)
	assert.Positive(t, got.bytes)
	assert.Equal(t, ports.DiagnosticBlockedUnmeasured, got.blocked)
}

func TestObserveDoesNotChargeCachedSnapshotsAsNewTraffic(t *testing.T) {
	var collections atomic.Int32
	observation := staticObservation{result: domainagent.HostResult{Status: domainagent.HostOK}}
	server := NewServer(ServerOptions{Collect: func(context.Context, bool) domainagent.Observation {
		collections.Add(1)
		return observation
	}, Interval: time.Hour})
	address, _ := serveGRPCTestServer(t, server)
	recorder := &hostagentDiagnostics{}
	client := NewClient(fixedStartTool(), dialTCPTestServer(address), recorder)
	defer client.Close()

	for range 2 {
		_, _, err := client.Observe(context.Background(), "remote", false)
		require.NoError(t, err)
	}

	assert.Equal(t, int32(1), collections.Load(), "the unchanged host produced only one collection snapshot")
	require.Len(t, recorder.records, 1, "only a snapshot frame that crossed the transport is observation traffic")
	assert.Positive(t, recorder.records[0].bytes)
}

func TestWriteMessageRecordsTheWriteRPCPayload(t *testing.T) {
	server := NewServer(ServerOptions{
		Write:   func(context.Context, relay.Write) error { return nil },
		Members: func(context.Context, string) ([]string, error) { return []string{"alice"}, nil },
	})
	address, _ := serveGRPCTestServer(t, server)
	recorder := &hostagentDiagnostics{}
	client := NewClient(fixedStartTool(), dialTCPTestServer(address), recorder)
	defer client.Close()
	write := relay.Write{
		Source: relay.Source{Host: "ssh:source", Team: "panemux", RowID: "row-1"},
		Team:   "panemux", From: "alice@ssh:source", To: "bob", Body: "sentinel body",
	}

	require.NoError(t, client.WriteMessage(context.Background(), host.Host("dev"), write))

	require.Len(t, recorder.records, 1)
	got := recorder.records[0]
	assert.Equal(t, "dev", got.host)
	assert.Equal(t, ports.DiagnosticMessage, got.kind)
	assert.Equal(t, proto.Size(relayWriteToProto(write)), got.bytes)
	assert.GreaterOrEqual(t, got.blocked, time.Duration(0))
}

func TestMeasuredRelayStreamCountsEnvelopeBytesWithoutRetainingContent(t *testing.T) {
	recorder := &hostagentDiagnostics{}
	inner := newFakeRelayStream(context.Background())
	stream := measureRelayStream(inner, host.Host("dev"), recorder)
	envelope := &hostagentpb.RelayEnvelope{Kind: &hostagentpb.RelayEnvelope_Row{Row: &hostagentpb.RelayRow{
		Seq: 1, RowId: "row-1", Team: "panemux", From: "alice", To: "bob", Body: "sentinel body",
		At: timestamppb.Now(),
	}}}

	require.NoError(t, stream.Send(envelope))
	require.Len(t, recorder.records, 1)
	got := recorder.records[0]
	assert.Equal(t, "dev", got.host)
	assert.Equal(t, ports.DiagnosticMessage, got.kind)
	assert.Equal(t, proto.Size(envelope), got.bytes)
	assert.GreaterOrEqual(t, got.blocked, time.Duration(0))
}

func TestMeasuredRelayStreamCountsIncomingMessageFrames(t *testing.T) {
	recorder := &hostagentDiagnostics{}
	inner := newFakeRelayStream(context.Background())
	row := relayProtoRowEnvelope(1, "panemux")
	row.GetRow().Body = strings.Repeat("x", 4096)
	inner.recvQueue = append(inner.recvQueue, row)
	inner.recvErr = io.EOF
	stream := measureRelayStream(inner, host.Host("dev"), recorder)
	handler := func(context.Context, relay.HistoryRow) (string, error) { return "", nil }

	err := receiveRelayRows(context.Background(), stream, "panemux", handler)
	require.Error(t, err)

	total := 0
	for _, record := range recorder.records {
		total += record.bytes
	}
	assert.GreaterOrEqual(t, total, proto.Size(row),
		"the received row frame crossed the relay transport and must be accounted")
}

func TestMeasuredRelayStreamDoesNotCountReceiveErrorsAsFrames(t *testing.T) {
	recorder := &hostagentDiagnostics{}
	inner := newFakeRelayStream(context.Background())
	inner.recvErr = errors.New("receive unavailable")
	stream := measureRelayStream(inner, host.Host("dev"), recorder)

	_, err := stream.Recv()
	require.Error(t, err)
	assert.Empty(t, recorder.records)
}
