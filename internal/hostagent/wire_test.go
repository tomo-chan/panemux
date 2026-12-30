package hostagent

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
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
	require.Equal(t, 2, Protocol-2, "the v2 transition exception currently coincides with N-2")
	for _, test := range []struct {
		name     string
		protocol int
		want     protocolDisposition
	}{
		{name: "N", protocol: Protocol, want: protocolGRPC},
		{name: "N-1", protocol: Protocol - 1, want: protocolGRPC},
		{name: "v2 SSH exec fallback", protocol: 2, want: protocolExecFallback},
		{name: "N-2", protocol: Protocol - 2, want: protocolExecFallback},
		{name: "older than the transition", protocol: Protocol - 3, want: protocolIncompatible},
		{name: "N+1", protocol: Protocol + 1, want: protocolIncompatible},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.Equal(t, test.want, dispositionForProtocol(test.protocol))
		})
	}
}

func TestGeneratedWirePackageIsCommitted(t *testing.T) {
	var _ hostagentpb.HostAgentClient
}
