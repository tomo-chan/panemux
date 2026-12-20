package tasks

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// assertSummarizerCancellationKillsProcessGroup checks a runner's shared
// cancellation contract for the agent-specific summarizer setup returns.
func assertSummarizerCancellationKillsProcessGroup(t *testing.T, setup func(string) SummarizeFunc, wantErr string) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	summarize := setup(pidFile)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if raw, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(raw), "\n") {
				cancel()
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	_, err := summarize(ctx, "x")
	require.EqualError(t, err, wantErr)
	raw, err := os.ReadFile(pidFile)
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	require.NoError(t, err)
	assert.Eventually(t, func() bool { return !processRunning(pid) }, 5*time.Second, 20*time.Millisecond)
}
