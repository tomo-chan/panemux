package hostagent

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
	"panemux/internal/agent"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/hostagent/hostagentpb"
)

func TestSnapshotWireRoundTripPreservesInternalMetadata(t *testing.T) {
	collected := time.Date(2026, 12, 31, 1, 2, 3, 456000000, time.UTC)
	started := collected.Add(-time.Hour)
	statusSince := collected.Add(-time.Minute)
	want := Message{
		Host: domainagent.HostResult{
			Name: "remote", Status: domainagent.HostOK, CollectedAt: &collected,
			UnreadableStateFiles: []domainagent.UnreadableStateFile{{
				Location: &domainagent.Location{Kind: domainagent.LocationTmux, TmuxSession: "work", Attachable: true},
				File:     "state.json", Reason: domainagent.UnreadableNotJSON, Detail: "invalid", PID: 42,
				SourceName: "full-state-name",
			}},
			BoardAgents: []domainagent.BoardAgent{{Agent: agent.Claude, PID: 42,
				Location: domainagent.Location{Kind: domainagent.LocationTmux, TmuxSession: "work", Attachable: true}}},
			CollectAvailability: map[agent.ID]domainagent.Availability{
				agent.Claude: {Agent: agent.Claude, Capability: "collect", Status: domainagent.Degraded,
					Reason: domainagent.ReasonUnknownFormat, Detail: "detail", ObservedVersion: "1.0"},
			},
		},
		Tasks: []domainagent.Task{{
			Host: "remote", ID: "ssh:remote:claude:s", Agent: "claude", SessionID: "s", CWD: "/workspace/user/project",
			State: domainagent.StateWait, WaitingFor: "permission", WaitSignature: "wait", PID: 42,
			Location:    domainagent.Location{Kind: domainagent.LocationOutside, PaneID: "%1"},
			StartedAt:   &started,
			StatusSince: &statusSince,
			Log:         &domainagent.LogVersion{File: "log", ModTime: 7, Size: 99},
		}},
	}

	got, err := messageFromProto(snapshotToProto(want))
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestSnapshotWireRejectsInvalidTimestamps(t *testing.T) {
	snapshot := snapshotToProto(Message{Host: domainagent.HostResult{CollectedAt: ptrTo(time.Now())}})
	snapshot.Host.CollectedAt.Seconds = -62135596801
	_, err := messageFromProto(snapshot)
	require.Error(t, err)
}

func ptrTo[T any](value T) *T { return &value }

func TestProtocolDispositionCoversCurrentAdjacentAndIncompatibleAgents(t *testing.T) {
	require.Equal(t, firstGRPCProtocol, Protocol,
		"the current protocol is still the first gRPC protocol; update these current-version cases when it moves")
	for _, test := range []struct {
		name     string
		protocol int
		want     protocolDisposition
	}{
		{name: "N", protocol: Protocol, want: protocolGRPC},
		{name: "N-1 below the first gRPC protocol", protocol: Protocol - 1, want: protocolIncompatible},
		{name: "v2 SSH exec fallback", protocol: 2, want: protocolExecFallback},
		{name: "before the SSH exec fallback", protocol: 1, want: protocolIncompatible},
		{name: "N+1", protocol: Protocol + 1, want: protocolIncompatible},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, dispositionForProtocol(test.protocol))
		})
	}
}

func TestProtocolDispositionAdmitsFirstGRPCProtocolAsNMinusOne(t *testing.T) {
	current := firstGRPCProtocol + 1
	for _, test := range []struct {
		name     string
		protocol int
		want     protocolDisposition
	}{
		{name: "future N", protocol: current, want: protocolGRPC},
		{name: "future N-1 at the gRPC floor", protocol: firstGRPCProtocol, want: protocolGRPC},
		{name: "future N-2 below the gRPC floor", protocol: firstGRPCProtocol - 1, want: protocolIncompatible},
		{name: "v2 remains SSH exec fallback", protocol: 2, want: protocolExecFallback},
		{name: "future N+1", protocol: current + 1, want: protocolIncompatible},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, dispositionForProtocolAt(test.protocol, current))
		})
	}
}

func TestGeneratedWirePackageIsCommitted(t *testing.T) {
	var _ hostagentpb.HostAgentClient
}

func TestSnapshotWireRejectsMissingAndMalformedShapes(t *testing.T) {
	require.Zero(t, locationFromProto(nil))
	_, err := messageFromProto(nil)
	require.Error(t, err)
	_, err = messageFromProto(&hostagentpb.Snapshot{})
	require.Error(t, err)
	_, err = snapshotState(nil)
	require.Error(t, err)

	invalid := &timestamppb.Timestamp{Seconds: -62135596801}
	for _, field := range []string{"status_since", "started_at"} {
		t.Run(field, func(t *testing.T) {
			snapshot := snapshotToProto(Message{Tasks: []domainagent.Task{{ID: "task"}}})
			if field == "status_since" {
				snapshot.Tasks[0].StatusSince = invalid
			} else {
				snapshot.Tasks[0].StartedAt = invalid
			}
			_, err = messageFromProto(snapshot)
			require.Error(t, err)
			_, err = snapshotState(snapshot)
			require.Error(t, err)
		})
	}
}
