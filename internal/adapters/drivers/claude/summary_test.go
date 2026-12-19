package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

const summarySessionID = "0f0e0d0c-0b0a-4908-8706-050403020100"

type Summary = ports.Summary
type SummarizeFunc = ports.SummarizeFunc

const (
	summaryInstruction  = ports.SummaryInstruction
	summarySchema       = ports.SummarySchema
	maxSummaryTextBytes = ports.MaxSummaryTextBytes
	maxSummaryRemaining = ports.MaxSummaryRemaining
	maxSummaryItemBytes = ports.MaxSummaryItemBytes
	maxModelIDBytes     = ports.MaxModelIDBytes
)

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

// The argv is hardened: no settings, hooks or
// MCP servers of the operator's, no slash commands, every acting tool denied
// by name, a session ID panemux minted and not persisted, and the fixed
// instruction as the only prompt, after "--". The conversation goes on stdin.
func TestSummaryArgs(t *testing.T) {
	args := summaryArgs(summarySessionID)

	assert.Equal(t, "-p", args[0])
	assert.Equal(t, []string{"--", summaryInstruction}, args[len(args)-2:], "the instruction is last, after --")
	assert.Contains(t, args, "--no-session-persistence")
	assert.Contains(t, args, "--strict-mcp-config")
	assert.Contains(t, args, "--disable-slash-commands")
	assert.Contains(t, args, "--output-format=json")
	assert.Contains(t, args, "--disallowedTools="+strings.Join(summaryDisallowedTools(), ","))
	assertFollowedBy(t, args, "--setting-sources", "")
	assertFollowedBy(t, args, "--session-id", summarySessionID)
	assertFollowedBy(t, args, "--json-schema", summarySchema)
	// Issue #353: the CLI's own system prompt is replaced, no tool is
	// offered, and a small model answers. The flags above stay.
	assertFollowedBy(t, args, "--system-prompt", summarySystemPrompt)
	assertFollowedBy(t, args, "--tools", "")
	assert.Contains(t, args, "--model=haiku")
	// The CLI still tells the model about the empty directory it runs in;
	// Haiku put that in a summary's remaining work until told not to.
	assert.Contains(t, summarySystemPrompt, "Say nothing about the environment you run in")
	assert.NotContains(t, args, "--bare", "--bare would take the CLI off the operator's login")

	for _, arg := range args[:len(args)-2] {
		assert.False(t, strings.HasPrefix(arg, "--allowedTools"), "no tool is allowed: %q", arg)
		assert.NotEqual(t, "--settings", arg, "no settings are passed")
		assert.NotEqual(t, "--resume", arg)
	}
}

func assertFollowedBy(t *testing.T, args []string, flag, value string) {
	t.Helper()
	for i, arg := range args[:len(args)-1] {
		if arg == flag {
			assert.Equal(t, value, args[i+1], "value of %s", flag)
			return
		}
	}
	assert.Failf(t, "flag missing", "%s in %q", flag, args)
}

func TestParseSummaryOutput(t *testing.T) {
	out := `{"type":"result","is_error":false,"structured_output":` +
		`{"summary":"  Fixed the race.  ","remaining":[" Run make check ","","Update docs"]}}`
	got, err := parseSummaryOutput([]byte(out))
	require.NoError(t, err)
	assert.Equal(t, Summary{Text: "Fixed the race.", Remaining: []string{"Run make check", "Update docs"}}, got)
}

func TestParseSummaryOutput_NothingRemaining(t *testing.T) {
	got, err := parseSummaryOutput([]byte(`{"is_error":false,"structured_output":{"summary":"Done.","remaining":[]}}`))
	require.NoError(t, err)
	assert.Equal(t, Summary{Text: "Done.", Remaining: []string{}}, got)
}

func TestParseSummaryOutput_IsBounded(t *testing.T) {
	items := make([]string, 0, maxSummaryRemaining+5)
	for range maxSummaryRemaining + 5 {
		items = append(items, `"`+strings.Repeat("r", 2*maxSummaryItemBytes)+`"`)
	}
	out := `{"is_error":false,"structured_output":{"summary":"` + strings.Repeat("s", 2*maxSummaryTextBytes) +
		`","remaining":[` + strings.Join(items, ",") + `]}}`
	got, err := parseSummaryOutput([]byte(out))
	require.NoError(t, err)
	assert.LessOrEqual(t, len(got.Text), maxSummaryTextBytes+len("…"))
	assert.Len(t, got.Remaining, maxSummaryRemaining)
	assert.LessOrEqual(t, len(got.Remaining[0]), maxSummaryItemBytes+len("…"))
}

// An error from claude is reported with a fixed message; what claude
// printed — which can quote the conversation — is not passed on.
func TestParseSummaryOutput_Errors(t *testing.T) {
	for name, out := range map[string]string{
		"not json":     "Invalid API key",
		"is_error":     `{"is_error":true,"subtype":"error_during_execution","result":"quoted secret"}`,
		"no structure": `{"is_error":false,"result":"quoted secret"}`,
		"no summary":   `{"is_error":false,"structured_output":{"summary":"  ","remaining":[]}}`,
		"wrong types":  `{"is_error":false,"structured_output":{"summary":1,"remaining":"x"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseSummaryOutput([]byte(out))
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "secret")
			assert.NotContains(t, err.Error(), "API key")
		})
	}
}

// fakeClaude writes a stand-in for claude that records its argv, working
// directory and stdin, then prints out.
func fakeClaude(t *testing.T, out string, exit int) (bin, record string) {
	t.Helper()
	dir := t.TempDir()
	record = filepath.Join(dir, "record")
	bin = filepath.Join(dir, "claude")
	script := "#!/bin/sh\n" +
		"{ pwd; for a in \"$@\"; do printf 'ARG:%s\\n' \"$a\"; done; echo STDIN:; cat; } >'" + record + "'\n" +
		"cat <<'EOF'\n" + out + "\nEOF\n" +
		"exit " + strconv.Itoa(exit) + "\n"
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o700)) //nolint:gosec // test fixture: an executable stand-in
	return bin, record
}

func TestClaudeSummarizer_RunsClaudeWithTheExcerptOnStdin(t *testing.T) {
	bin, record := fakeClaude(t, `{"is_error":false,"structured_output":{"summary":"S","remaining":["a"]}}`, 0)
	summarize := newClaudeSummarizer(bin, strings.NewReader(strings.Repeat("\x01", 16)))

	got, err := summarize(context.Background(), "[user] hello")
	require.NoError(t, err)
	assert.Equal(t, Summary{Text: "S", Remaining: []string{"a"}}, got)

	data, err := os.ReadFile(record)
	require.NoError(t, err)
	text := string(data)
	dir, _, _ := strings.Cut(text, "\n")
	assert.Contains(t, filepath.Base(dir), "panemux-summary-", "claude runs in an empty directory of its own")
	_, statErr := os.Stat(dir) //nolint:gosec // test: the path the stand-in recorded
	assert.True(t, os.IsNotExist(statErr), "the directory is removed afterwards")
	assert.Contains(t, text, "ARG:--session-id\nARG:01010101-0101-4101-8101-010101010101\n", "a minted v4 UUID")
	assert.True(t, strings.HasSuffix(text, "STDIN:\n[user] hello"), "the excerpt is claude's stdin: %q", text)
}

func TestClaudeSummarizer_Failures(t *testing.T) {
	t.Run("exit status", func(t *testing.T) {
		bin, _ := fakeClaude(t, "Not logged in", 1)
		_, err := newClaudeSummarizer(bin, nil)(context.Background(), "x")
		require.EqualError(t, err, "claude exited with status 1")
	})
	t.Run("missing binary", func(t *testing.T) {
		_, err := newClaudeSummarizer(filepath.Join(t.TempDir(), "claude"), nil)(context.Background(), "x")
		require.Error(t, err)
	})
	t.Run("context ends", func(t *testing.T) {
		dir := t.TempDir()
		bin := filepath.Join(dir, "claude")
		pidFile := filepath.Join(dir, "child.pid")
		// A child keeps stdout open, as a real claude's own children could.
		script := []byte("#!/bin/sh\nsleep 30 &\necho $! > '" + pidFile + "'\nwait\n")
		require.NoError(t, os.WriteFile(bin, script, 0o700)) //nolint:gosec // test fixture: an executable stand-in
		// The context ends once the child is known to exist, not after a fixed
		// delay: a loaded machine can take longer than any short delay to start
		// sh, which would then be killed before it wrote the child's pid.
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
		started := time.Now()
		_, err := newClaudeSummarizer(bin, nil)(ctx, "x")
		require.EqualError(t, err, "claude did not finish summarizing in time")
		assert.Less(t, time.Since(started), 5*time.Second, "the child holding stdout does not delay the return")

		raw, err := os.ReadFile(pidFile)
		require.NoError(t, err)
		childPID, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		require.NoError(t, err)
		assert.Eventually(t, func() bool { return !processRunning(childPID) }, 5*time.Second, 20*time.Millisecond,
			"claude's own children are killed with it")
	})
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

func TestClaudeSummarizer_SetupFailures(t *testing.T) {
	bin, record := fakeClaude(t, `{"is_error":false,"structured_output":{"summary":"S","remaining":[]}}`, 0)

	_, err := newClaudeSummarizer(bin, failingReader{})(context.Background(), "x")
	require.Error(t, err, "no session ID can be minted")

	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	_, err = newClaudeSummarizer(bin, nil)(context.Background(), "x")
	require.Error(t, err, "no directory to run claude in")
	_, statErr := os.Stat(record)
	assert.True(t, os.IsNotExist(statErr), "claude never ran")
}

// Claude answers with its default model, and says nothing, when Haiku is not
// among the models the account may use (issue #353): modelUsage names the
// model that answered, and that is reported — never anything else claude said.
func TestParseSummaryOutput_ReportsAModelOtherThanHaiku(t *testing.T) {
	cases := map[string]struct {
		usage string
		want  string
	}{
		"no model usage":        {usage: ``, want: ""},
		"empty model usage":     {usage: `,"modelUsage":{}`, want: ""},
		"haiku":                 {usage: `,"modelUsage":{"claude-haiku-5-5":{"costUSD":0.001}}`, want: ""},
		"haiku in another case": {usage: `,"modelUsage":{"Claude-HAIKU-6":{}}`, want: ""},
		"the default model":     {usage: `,"modelUsage":{"claude-opus-5-5":{"costUSD":0.05}}`, want: "claude-opus-5-5"},
		"haiku and another": {
			usage: `,"modelUsage":{"claude-haiku-5-5":{},"claude-sonnet-5-5":{}}`, want: "claude-sonnet-5-5",
		},
		"two others, the first": {
			usage: `,"modelUsage":{"claude-sonnet-5-5":{},"claude-opus-5-5":{}}`, want: "claude-opus-5-5",
		},
		"a context window alias": {usage: `,"modelUsage":{"claude-opus-5-5[1m]":{}}`, want: "claude-opus-5-5[1m]"},
		"a name that is no ID": {
			usage: `,"modelUsage":{"Fix the race; see /workspace/user/project":{}}`, want: unknownModel,
		},
		"a name too long": {
			usage: `,"modelUsage":{"` + strings.Repeat("a", maxModelIDBytes+1) + `":{}}`, want: unknownModel,
		},
		"a name at the limit": {
			usage: `,"modelUsage":{"` + strings.Repeat("a", maxModelIDBytes) + `":{}}`,
			want:  strings.Repeat("a", maxModelIDBytes),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			out := `{"is_error":false,"structured_output":{"summary":"Done.","remaining":[]}` + tc.usage + `}`
			got, err := parseSummaryOutput([]byte(out))
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.UnexpectedModel)
		})
	}
}

// The list is the summarizer's only argv-level denial that survives a
// permissions override; see summaryDisallowedTools for the experiment.
func TestSummaryDisallowedToolsCoversActingTools(t *testing.T) {
	deny := summaryDisallowedTools()
	for _, tool := range []string{"Bash", "Write", "Edit", "Read", "Agent", "Task", "WebFetch", "Monitor"} {
		assert.Contains(t, deny, tool, "%s can act and must be denied by name", tool)
	}
	assert.NotContains(t, deny, "*", "a wildcard was rejected on evidence")
}
