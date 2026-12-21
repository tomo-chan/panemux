package claude

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsClaudeProcess(t *testing.T) {
	cases := map[string]bool{
		"claude": true,
		"/home/u/.local/share/claude/versions/2.1.3":                  true,
		"node /usr/lib/node_modules/@anthropic-ai/claude-code/cli.js": true,
		"BUN /x/claude-code/cli.js":                                   true,
		"deno run claude":                                             false,
		"deno claude":                                                 true,
		"python claude":                                               false,
		"vim /home/u/.claude/settings.json":                           false,
		"tail -f /x/claude":                                           false,
		nodeInterpreter:                                               false,
		"":                                                            false,
		"/opt/Claude-Code/bin/x":                                      false,
	}
	for command, want := range cases {
		assert.Equal(t, want, IsClaudeProcess(command, ""), command)
	}
}

func TestIsInteractiveClaude(t *testing.T) {
	cases := map[string]bool{
		"claude":                       true,
		"claude --resume abc":          true,
		"claude -p hi":                 false,
		"claude --print":               false,
		"node x/claude-code/cli.js -p": false,
		"vim -p":                       false,
		"":                             false,
	}
	for command, want := range cases {
		assert.Equal(t, want, IsInteractiveClaude(command, ""), command)
	}
}

type claudeExecutableCase struct {
	name        string
	command     string
	executable  string
	argv        []string
	process     bool
	interactive bool
}

func assertClaudeExecutableCases(t *testing.T, cases []claudeExecutableCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.process, IsClaudeProcess(tc.command, tc.executable, tc.argv), "process")
			assert.Equal(t, tc.interactive, IsInteractiveClaude(tc.command, tc.executable, tc.argv), "interactive")
		})
	}
}

// The executable path, rather than a whitespace-separated fragment of the
// command column, decides whether a process is Claude Code. These are the
// desktop application paths and spaced CLI installations of issue #629, with
// placeholder user directories.
func TestClaudeProcessExecutablePathWithSpaces(t *testing.T) {
	const (
		helper     = "/Applications/Claude.app/Contents/Frameworks/Claude Helper.app/Contents/MacOS/Claude Helper"
		app        = "/Applications/Claude.app/Contents/MacOS/Claude"
		desktopCLI = "/Users/demo/Library/Application Support/Claude/claude-code-fixed/a/claude.app/Contents/MacOS/claude"
		spacedCLI  = "/Users/demo/home dir with spaces/.local/bin/claude"
		versioned  = "/Users/demo/home dir with spaces/.local/share/claude/versions/2.1.3"
	)
	assertClaudeExecutableCases(t, []claudeExecutableCase{
		{name: "desktop helper is not the CLI", command: helper + " --type=renderer", executable: helper},
		{name: "desktop application is not the CLI", command: app, executable: app},
		{
			name: "desktop Claude Code", command: desktopCLI + " --args-from-env", executable: desktopCLI,
			process: true, interactive: true,
		},
		{
			name: "desktop Claude Code print is headless", command: desktopCLI + " -p hello",
			executable: desktopCLI, process: true,
		},
		{
			name: "CLI below a home directory with spaces", command: spacedCLI + " --verbose",
			executable: spacedCLI, process: true, interactive: true,
		},
		{
			name: "versioned CLI below a path with spaces", command: versioned, executable: versioned,
			process: true, interactive: true,
		},
		{
			name:       "upper-case executable is not the lower-case CLI",
			command:    "/usr/local/bin/CLAUDE",
			executable: "/usr/local/bin/CLAUDE",
		},
	})
}

// Exact argv carries the boundary that the rendered command cannot represent
// for a script or symlink below a directory with spaces.
func TestClaudeProcessExactArgvWithSpaces(t *testing.T) {
	const (
		spacedCLI  = "/Users/demo/home dir with spaces/.local/bin/claude"
		versioned  = "/Users/demo/home dir with spaces/.local/share/claude/versions/2.1.3"
		nodeScript = "/home/demo/home dir with spaces/.npm/lib/node_modules/@anthropic-ai/claude-code/cli.js"
	)
	assertClaudeExecutableCases(t, []claudeExecutableCase{
		{
			name:       "node script below a directory with spaces is not detected without exact argv",
			command:    nodeInterpreter + " " + nodeScript,
			executable: "/usr/bin/node",
		},
		{
			name:        "exact argv keeps the spaced node script interactive",
			command:     nodeInterpreter + " " + nodeScript,
			executable:  "/usr/bin/node",
			argv:        []string{nodeInterpreter, nodeScript},
			process:     true,
			interactive: true,
		},
		{
			name:       "exact argv does not mistake a later script-shaped argument for argv1",
			command:    nodeInterpreter + " /opt/other.js " + nodeScript,
			executable: "/usr/bin/node",
			argv:       []string{nodeInterpreter, "/opt/other.js", nodeScript},
		},
		{
			name:        "native Claude below versions reached through a symlink",
			command:     "/home/demo/bin/claude --verbose",
			executable:  versioned,
			argv:        []string{"/home/demo/bin/claude", "--verbose"},
			process:     true,
			interactive: true,
		},
		{
			name:        "exact argv is the fallback when the executable is unreadable",
			command:     spacedCLI + " --verbose",
			argv:        []string{spacedCLI, "--verbose"},
			process:     true,
			interactive: true,
		},
	})
}

// Without exact argv, the rendered command's first whitespace-separated
// script field is the only script candidate. The npm cli.js path is data when
// it appears later in another node program's arguments, even if it sits below
// a directory whose spaces make the rendered boundary ambiguous.
func TestClaudeProcessDoesNotSearchTheWholeCommand(t *testing.T) {
	const spacedScript = "/home/demo/home dir with spaces/.npm/lib/node_modules/@anthropic-ai/claude-code/cli.js"
	assertClaudeExecutableCases(t, []claudeExecutableCase{
		{
			name:        "npm script without spaces remains the argv1 fallback",
			command:     nodeInterpreter + " /usr/lib/node_modules/@anthropic-ai/claude-code/cli.js",
			executable:  nodeInterpreter,
			process:     true,
			interactive: true,
		},
		{
			name:       "a later script-shaped argument is not argv1",
			command:    nodeInterpreter + " /opt/other.js " + spacedScript,
			executable: nodeInterpreter,
		},
	})
}

func TestInteractiveClaudeFailsClosedWhenTheExecutableSpellingDoesNotMatch(t *testing.T) {
	assert.False(t,
		IsInteractiveClaude("claude -p hello", "/usr/local/libexec/claude"),
		"a bare argv0 is not stripped from a resolved Claude")
}
