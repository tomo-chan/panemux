package app

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAgentObservationAndTransparentFallback(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(map[bool]string{false: "agent", true: "exec fallback"}[failure], func(t *testing.T) {
			calls := 0
			svc := newTestService(testOptions{Observe: func(context.Context, string, bool) (HostResult, []Task, error) {
				if failure {
					return HostResult{}, nil, errors.New("agent timed out")
				}
				return HostResult{Status: HostOK}, []Task{{ID: "agent"}}, nil
			}, RunLocal: func(context.Context, string) ([]byte, error) {
				calls++
				return fullOutput("::panemux-tasks v2", "::now 1000", "::end"), nil
			}})
			defer svc.Close()
			result, list := svc.CollectHostLive(context.Background(), "")
			require.Equal(t, HostOK, result.Status)
			if failure {
				require.Equal(t, 1, calls)
			} else {
				require.Zero(t, calls)
				require.Equal(t, "agent", list[0].ID)
			}
		})
	}
}
