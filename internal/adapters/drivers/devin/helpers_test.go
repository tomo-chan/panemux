package devin

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/homedir"
	"panemux/internal/ports"
)

type Summary = ports.Summary
type SummarizeFunc = ports.SummarizeFunc
type LogVersion = ports.LogVersion
type transcriptData = ports.TranscriptData

var (
	ErrInvalidSummary = ports.ErrInvalidSummary
	ErrNoTranscript   = ports.ErrNoTranscript
)

const (
	summaryInstruction        = ports.SummaryInstruction
	summaryInstructionDetails = ports.SummaryInstructionDetails
	maxSummaryTextBytes       = ports.MaxSummaryTextBytes
	maxSummaryRemaining       = ports.MaxSummaryRemaining
	maxSummaryItemBytes       = ports.MaxSummaryItemBytes
	transcriptHeadBytes       = ports.TranscriptHeadBytes
	transcriptTailBytes       = ports.TranscriptTailBytes
	excerptFirstBytes         = ports.ExcerptFirstBytes
	excerptMessageBytes       = ports.ExcerptMessageBytes
	excerptRecentBytes        = ports.ExcerptRecentBytes
	excerptFirstHeading       = ports.ExcerptFirstHeading
	excerptRecentHeading      = ports.ExcerptRecentHeading
)

func parseTranscriptOutput(out []byte) (transcriptData, error) {
	return ports.ParseTranscriptOutput(out)
}

func messageText(content json.RawMessage) string {
	return ports.MessageText(content)
}

func lines(ls ...string) []byte {
	return []byte(strings.Join(ls, "\n") + "\n")
}

func transcriptOutput(size int, body string) []byte {
	return []byte("::panemux-transcript v1 " + strconv.Itoa(size) + "\n" + body + "\n::end\n")
}

func runLocal(ctx context.Context, script string) ([]byte, error) {
	home, err := homedir.Dir()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "sh", "-s", "--")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = append(os.Environ(), "HOME="+home)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

func writeExecutable(t *testing.T, path, script string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700)) //nolint:gosec // G306: it has to be executable
}

// processRunning reports whether pid is a process that has not exited. An
// exited child nobody has reaped yet still answers signal 0, so on Linux its
// state in /proc is read as well.
func processRunning(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	if runtime.GOOS != "linux" {
		return true
	}
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	return len(fields) > 0 && fields[0] != "Z"
}

// assertSummarizerCancellationKillsProcessGroup checks the runner's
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
