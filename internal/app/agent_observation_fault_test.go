package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/host"
)

func TestAgentFullObservationMaintainsHooksAndDismissalBoundary(t *testing.T) {
	observed := 0
	svc := newTestService(testOptions{Observe: func(context.Context, string, bool) (HostResult, []Task, error) {
		return HostResult{Status: HostOK}, []Task{{ID: "live", WaitSignature: "permission"}}, nil
	}, AfterCollection: func(host.Host) { observed++ }, RunLocal: func(context.Context, string) ([]byte, error) {
		return fullOutput("::panemux-tasks v2", "::now 1000", "::end"), nil
	}})
	defer svc.Close()
	result, list := svc.CollectHostSnapshot(context.Background(), "")
	require.Equal(t, HostOK, result.Status)
	require.Equal(t, "live", list[0].ID)
	require.Equal(t, 1, observed)
	require.NoError(t, svc.DismissWait("permission"))
	_, _, ok := svc.agentObservation(context.Background(), "", true)
	require.False(t, ok)
	_, _, ok = svc.agentObservation(context.Background(), "unconfigured", true)
	require.False(t, ok)
}
