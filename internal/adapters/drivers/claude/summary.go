package claude

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"panemux/internal/ports"
)

// Claude Code's summary runner (issue #258).
//
// Every flag of the Claude argv was checked against the real CLI
// (docs/security/tasks.md): no user, project or local settings (so none of the
// operator's hooks run and no CLAUDE.md is read), no MCP server, no slash
// commands, and every tool that can act denied by name. On top of it, no
// tool is offered at all, the CLI's own system prompt is replaced by a fixed
// one and a small model answers (issue #353). The conversation
// excerpt — text from a host's log, which panemux does not control — goes
// on stdin, never into argv; the prompt argument is a fixed instruction
// after "--". Nothing goes through a shell.

const (
	// claudeBin is the command summaries run: a literal, found on the
	// panemux process's PATH.
	claudeBin = "claude"
	// summaryWaitDelay bounds the wait for the runner's output to close after
	// its process group was killed.
	summaryWaitDelay = time.Second
)

// summarySystemPrompt replaces the CLI's own system prompt, which is written
// for a coding agent and was most of a summary's input (issue #353). It is a
// compile-time literal, like ports.SummaryInstruction.
const summarySystemPrompt = "You summarize excerpts of coding-agent conversation logs for a dashboard. " +
	"Describe only the conversation in the excerpt on standard input. " +
	"Say nothing about the environment you run in — your working directory, its files or git state, " +
	"the date or your tools — which has nothing to do with that conversation. " +
	"Answer only with the structured output requested."

// summaryModel is the model that summarizes: the CLI's alias for its
// current Haiku, which answered as well as the default model at a small
// fraction of its cost (issue #353).
const summaryModel = "haiku"

// maxModelIDBytes bounds a model ID read from claude's answer, and
// validModelID is the shape one has; a name that is not one is reported as
// unknownModel, since it could be any text.
const (
	maxModelIDBytes = 100
	unknownModel    = "unknown"
)

var validModelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/\[\]-]*$`)

// summaryArgs is the argv after the command name.
func summaryArgs(sessionID string) []string {
	return []string{
		"-p",
		// A session ID of panemux's own, and nothing written to disk:
		// without --session-id the CLI reports the ambient session's ID.
		"--session-id", sessionID,
		"--no-session-persistence",
		"--output-format=json",
		"--json-schema", ports.SummarySchema,
		"--strict-mcp-config",
		"--setting-sources", "",
		"--disable-slash-commands",
		// No tool is needed to summarize text; every tool that can act is
		// refused by name.
		"--disallowedTools=" + strings.Join(summaryDisallowedTools(), ","),
		// Nor is any tool offered: --tools "" leaves the request without
		// their definitions, and --system-prompt without the CLI's own
		// coding-agent prompt (issue #353).
		"--tools", "",
		"--system-prompt", summarySystemPrompt,
		"--model=" + summaryModel,
		"--",
		ports.SummaryInstruction,
	}
}

// RunnerVersion holds Claude's system prompt and model, which decide its
// answer too (issue #353).
func (Driver) RunnerVersion() string {
	return ports.SummaryInstruction + "\x00" + summarySystemPrompt + "\x00" + summaryModel
}

func (Driver) UnexpectedModelWarning(model string) string {
	return fmt.Sprintf("claude answered with %s, not %s, which costs many times more; "+
		"the account's availableModels setting may not allow %s", model, summaryModel, summaryModel)
}

func (Driver) NewSummarizer() ports.SummarizeFunc { return newClaudeSummarizer(claudeBin, nil) }

// newClaudeSummarizer runs bin — the literal claudeBin in production — with
// summaryArgs, in an empty directory of its own, with the excerpt on stdin.
// rnd mints the session ID; nil means crypto/rand.
func newClaudeSummarizer(bin string, rnd io.Reader) ports.SummarizeFunc {
	if rnd == nil {
		rnd = rand.Reader
	}
	return func(ctx context.Context, excerpt string) (ports.Summary, error) {
		sessionID, err := newSessionID(rnd)
		if err != nil {
			return ports.Summary{}, err
		}
		dir, err := os.MkdirTemp("", "panemux-summary-")
		if err != nil {
			return ports.Summary{}, fmt.Errorf("create summary directory: %w", err)
		}
		defer os.RemoveAll(dir) //nolint:errcheck // a leftover empty temp directory is harmless

		// G204: bin is the literal claudeBin, and summaryArgs is argv, not a
		// command line.
		cmd := exec.CommandContext(ctx, bin, summaryArgs(sessionID)...) //nolint:gosec // see above
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader(excerpt)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		cmd.WaitDelay = summaryWaitDelay
		out, err := cmd.Output()
		if err != nil {
			if ctx.Err() != nil {
				return ports.Summary{}, errors.New("claude did not finish summarizing in time")
			}
			if errors.Is(err, exec.ErrNotFound) {
				return ports.Summary{}, errors.New("claude CLI was not found on the panemux host")
			}
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				return ports.Summary{}, fmt.Errorf("claude exited with status %d", exit.ExitCode())
			}
			return ports.Summary{}, fmt.Errorf("run claude: %w", err)
		}
		return parseSummaryOutput(out)
	}
}

// summaryResult is the part of `claude -p --output-format=json` read here.
type summaryResult struct {
	StructuredOutput *struct {
		Summary   string   `json:"summary"`
		Remaining []string `json:"remaining"`
	} `json:"structured_output"`
	ModelUsage map[string]json.RawMessage `json:"modelUsage"`
	Subtype    string                     `json:"subtype"`
	IsError    bool                       `json:"is_error"`
}

// parseSummaryOutput reads claude's answer. Its errors are fixed messages:
// claude's own text can quote the conversation, so none of it is passed on.
func parseSummaryOutput(out []byte) (ports.Summary, error) {
	var result summaryResult
	if err := json.Unmarshal(out, &result); err != nil {
		return ports.Summary{}, errors.New("claude's answer was not JSON")
	}
	if result.IsError {
		return ports.Summary{}, errors.New("claude reported an error while summarizing")
	}
	if result.StructuredOutput == nil {
		return ports.Summary{}, errors.New("claude's answer had no summary")
	}
	summary := ports.Summary{
		Text:      ports.TruncateUTF8(strings.TrimSpace(result.StructuredOutput.Summary), ports.MaxSummaryTextBytes),
		Remaining: []string{},
	}
	if summary.Text == "" {
		return ports.Summary{}, errors.New("claude's answer had no summary")
	}
	for _, item := range result.StructuredOutput.Remaining {
		if len(summary.Remaining) == ports.MaxSummaryRemaining {
			break
		}
		if item = strings.TrimSpace(item); item != "" {
			summary.Remaining = append(summary.Remaining, ports.TruncateUTF8(item, ports.MaxSummaryItemBytes))
		}
	}
	summary.UnexpectedModel = unexpectedModel(result.ModelUsage)
	return summary, nil
}

// unexpectedModel is the first model, by name, in claude's modelUsage that
// is not a Haiku, or "" when every one is.
func unexpectedModel(usage map[string]json.RawMessage) string {
	models := slices.Sorted(maps.Keys(usage))
	for _, model := range models {
		if strings.Contains(strings.ToLower(model), "haiku") {
			continue
		}
		if !validModelIDString(model) {
			return unknownModel
		}
		return model
	}
	return ""
}

// validModelIDString reports whether s can be shown and logged as a model ID.
func validModelIDString(s string) bool {
	return len(s) <= maxModelIDBytes && validModelID.MatchString(s)
}
