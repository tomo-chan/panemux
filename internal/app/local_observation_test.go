package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLocalObservationRendersHostWithoutRepeatingCollection(t *testing.T) {
	calls := 0
	svc := newTestService(testOptions{RunLocal: func(context.Context, string) ([]byte, error) {
		calls++
		return fullOutput("::panemux-tasks v2", "::now 1000",
			"::section ps", "10 1 claude", "::section tmux", "10 1:1 work", "::end"), nil
	}})
	t.Cleanup(svc.Close)
	observation := svc.ReadLocalObservation(context.Background(), true)
	a, _ := observation.Snapshot("alpha")
	b, _ := observation.Snapshot("beta")
	require.Equal(t, 1, calls)
	require.Equal(t, "alpha", a.Name)
	require.Equal(t, "beta", b.Name)
	require.Equal(t, HostOK, a.Status)
	require.Len(t, a.BoardAgents, 1)
}
