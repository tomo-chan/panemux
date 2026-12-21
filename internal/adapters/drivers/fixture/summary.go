//go:build panemux_fixture_agent

package fixture

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"panemux/internal/ports"
)

const fixtureSummaryWaitDelay = time.Second

func (Driver) ValidSummarySessionID(id string) bool { return validUUID.MatchString(id) }

// LogScript prints the log of a session ID the source accepted; the ID is a
// UUID, so it holds nothing the shell would read.
func (d Driver) LogScript(sessionID string, _ ports.LogVersion) (string, error) {
	if !d.ValidSummarySessionID(sessionID) {
		return "", fmt.Errorf("%w: session ID %q", ports.ErrInvalidSummary, sessionID)
	}
	return `cat -- "$HOME/.panemux-fixture-agent/logs/` + sessionID + `.log" 2>/dev/null; exit 0` + "\n", nil
}

// Excerpt is the text of the log's lines, each a JSON object with a "text"
// field, cut to the same size as the other drivers' excerpts. A line that is
// not one makes the log unreadable rather than half read.
func (Driver) Excerpt(out []byte, _ string) (string, bool, error) {
	var texts []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		var entry struct {
			Text *string `json:"text"`
		}
		if json.Unmarshal([]byte(line), &entry) != nil || entry.Text == nil {
			return "", false, errors.New("the fixture agent's log could not be read")
		}
		texts = append(texts, *entry.Text)
	}
	if len(texts) == 0 {
		return "", false, nil
	}
	return ports.TruncateUTF8(strings.Join(texts, "\n"), ports.TranscriptHeadBytes+ports.TranscriptTailBytes), true, nil
}

func (Driver) SourceVersion() string { return "" }

func (Driver) RunnerVersion() string { return "fixture-summary-1" }

// UnexpectedModelWarning is "": the fake CLI has no model to report.
func (Driver) UnexpectedModelWarning(string) string { return "" }

func (Driver) NewSummarizer() ports.SummarizeFunc { return newSummarizer(AgentID) }

// newSummarizer summarizes with the fake CLI's one-shot mode. bin is the
// literal fixture CLI name in production; tests pass a stub.
func newSummarizer(bin string) ports.SummarizeFunc {
	return func(ctx context.Context, excerpt string) (ports.Summary, error) {
		// G204: bin is the literal fixture CLI name (or a test's stub), and
		// the argument is a constant.
		cmd := exec.CommandContext(ctx, bin, "--print") //nolint:gosec // see above
		cmd.Stdin = strings.NewReader(excerpt)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = fixtureSummaryWaitDelay
		out, err := cmd.Output()
		switch {
		case err == nil:
			return parseFixtureSummary(out)
		case ctx.Err() != nil:
			return ports.Summary{}, errors.New("the fixture agent did not finish summarizing in time")
		case errors.Is(err, exec.ErrNotFound):
			return ports.Summary{}, errors.New(AgentID + " CLI was not found on the panemux host")
		default:
			return ports.Summary{}, errors.New("the fixture agent failed to summarize")
		}
	}
}

// parseFixtureSummary reads {"summary": ..., "remaining": [...]}, bounded as
// every summary is. Its errors are fixed messages.
func parseFixtureSummary(out []byte) (ports.Summary, error) {
	var answer struct {
		Summary   string   `json:"summary"`
		Remaining []string `json:"remaining"`
	}
	if err := json.Unmarshal(out, &answer); err != nil {
		return ports.Summary{}, errors.New("the fixture agent's answer was not JSON")
	}
	summary := ports.Summary{
		Text:      ports.TruncateUTF8(strings.TrimSpace(answer.Summary), ports.MaxSummaryTextBytes),
		Remaining: []string{},
	}
	if summary.Text == "" {
		return ports.Summary{}, errors.New("the fixture agent's answer had no summary")
	}
	for _, item := range answer.Remaining {
		if len(summary.Remaining) == ports.MaxSummaryRemaining {
			break
		}
		if item = strings.TrimSpace(item); item != "" {
			summary.Remaining = append(summary.Remaining, ports.TruncateUTF8(item, ports.MaxSummaryItemBytes))
		}
	}
	return summary, nil
}
