package codex

import (
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Command lines the agents' Task rules are checked against. Codex's exact
// lower-case executable-name rule makes the upper-case rows deliberate negatives;
// Devin's legacy rule remains case-insensitive.
var taskRuleSampleCommands = []string{
	"claude", "/usr/local/bin/claude --verbose", "claude -p hello", "claude-code",
	"/home/user/.local/share/claude/versions/2.1.0", "claude --resume 5d0b91c2",
	"node /usr/lib/node_modules/@anthropic-ai/claude-code/cli.js",
	"bun /opt/claude-code/cli.js --continue", "deno run claude/cli.ts",
	"codex", "/usr/local/bin/codex --yolo", "codex exec 'fix it'", "codex app-server --listen unix://",
	"/opt/homebrew/bin/codex resume 01a0e2b9-d054-7cc2-9278-000000000001", "codex -c model=o3 review",
	"codex-helper", "/usr/local/bin/codexx", "node /opt/codex/cli.js",
	"devin", "/usr/local/bin/devin --cloud", "devin -p hi", "devin acp", "devin-helper",
	"/Applications/Claude.app/Contents/MacOS/CLAUDE", "/opt/Claude-Code/bin/x", "NODE /x/Claude/cli.js",
	"/usr/local/bin/CODEX", "Codex resume", "/usr/local/bin/DEVIN", "Devin --cloud",
}

// The codex/open section's own filter — the base name of a process's
// program — passes every process codex's Task rule takes, and nothing else:
// a process it drops is never matched to its open rollout.
func TestCodexOpenFilter_PassesEveryProcessTheTaskRuleTakes(t *testing.T) {
	var program string
	for _, m := range regexp.MustCompile(`awk -F '\\t' '([^']*)'`).FindAllStringSubmatch(codexOpenScript, -1) {
		if strings.Contains(m[1], `$1 == "C"`) {
			program = m[1]
			break
		}
	}
	require.NotEmpty(t, program, "codex/open's executable filter awk program")
	var rows []string
	want := map[string]bool{}
	for i, command := range taskRuleSampleCommands {
		pid := strconv.Itoa(1000 + i)
		executable := strings.Fields(command)[0]
		rows = append(rows, "C\t"+pid+"\t05:00\t"+command, "E\t"+pid+"\t"+executable)
		want[pid] = IsCodexProgram(command, "")
	}
	for i, tc := range []struct{ command, executable string }{
		{
			command:    "/Users/demo/home dir with spaces/.local/bin/codex --yolo",
			executable: "/Users/demo/home dir with spaces/.local/bin/codex",
		},
		{
			command: "/Applications/ChatGPT.app/Contents/Frameworks/Codex Framework.framework/Versions/A/Helpers/" +
				"Codex (Aperitif).app/Contents/MacOS/Codex (Aperitif) --type=utility",
			executable: "/Applications/ChatGPT.app/Contents/Frameworks/Codex Framework.framework/Versions/A/Helpers/" +
				"Codex (Aperitif).app/Contents/MacOS/Codex (Aperitif)",
		},
	} {
		pid := strconv.Itoa(2000 + i)
		rows = append(rows, "C\t"+pid+"\t05:00\t"+tc.command, "E\t"+pid+"\t"+tc.executable)
		want[pid] = IsCodexProgram(tc.command, tc.executable)
	}
	cmd := exec.Command("awk", "-F", "\t", program) //nolint:gosec // the program is codexOpenScript's own constant
	cmd.Stdin = strings.NewReader(strings.Join(rows, "\n") + "\n")
	out, err := cmd.Output()
	require.NoError(t, err)

	got := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		pid, etime, ok := strings.Cut(line, "\t")
		require.True(t, ok, "%q", line)
		assert.Equal(t, "05:00", etime, "%q", line)
		got[pid] = true
	}
	for pid, pass := range want {
		assert.Equal(t, pass, got[pid], "pid %s", pid)
	}
	assert.True(t, slices.ContainsFunc(taskRuleSampleCommands, func(command string) bool {
		return IsCodexProgram(command, "")
	}))
}
