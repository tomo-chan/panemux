package agent

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProcessRuleMatch(t *testing.T) {
	rule := ProcessRule{Patterns: []string{"claude", "claude-*"}, ExcludeTokens: []string{"-p", "--print"}}
	cases := map[string]struct{ binary, match bool }{
		"":                                  {false, false},
		"   ":                               {false, false},
		"claude":                            {true, true},
		"/usr/local/bin/CLAUDE --resume x":  {true, true},
		"claude-nightly":                    {true, true},
		"claude -p hi":                      {true, false},
		"claude chat --print":               {true, false},
		"claude hello-p":                    {true, true},
		"claudex":                           {false, false},
		"xclaude":                           {false, false},
		"node /opt/claude/cli.js":           {false, false},
		"bash -c claude":                    {false, false},
		"/home/u/.local/bin/claude-code -p": {true, false},
	}
	for command, want := range cases {
		assert.Equal(t, want.binary, rule.MatchBinary(command), "MatchBinary(%q)", command)
		assert.Equal(t, want.match, rule.Match(command), "Match(%q)", command)
	}
}

func TestMatchBoardProcess(t *testing.T) {
	cases := map[string]string{
		"claude":                  "claude",
		"claude-code":             "claude",
		"claude-beta --model x":   "claude",
		"codex":                   "codex",
		"codex-nightly":           "codex",
		"cursor-agent":            "cursor",
		"cursor-agent-1":          "cursor",
		"gemini":                  "gemini",
		"gemini-2":                "gemini",
		"/usr/bin/grok":           "grok-build",
		"grok-build":              "grok-build",
		"opencode":                "opencode",
		"opencode-dev":            "opencode",
		"claude -p hi":            "",
		"claude --print":          "",
		"codex exec ls":           "",
		"cursor":                  "",
		"python worker.py":        "",
		"":                        "",
		"node /opt/claude/cli.js": "",
		"devin":                   "devin",
		"/usr/local/bin/devin":    "devin",
		"devin-beta":              "devin",
		"devin -p hi":             "",
		"devin --print":           "",
		"devin acp":               "",
		"devin daemon":            "",
		"devin connect ABC123":    "",
		"devin worker start":      "",
	}
	for command, want := range cases {
		d, ok := MatchBoardProcess(command)
		assert.Equal(t, want != "", ok, command)
		assert.Equal(t, want, string(d.ID), command)
	}
}

// MatchInteractiveSession is the pane header's rule, and it is the task
// board's Task rule. The rows marked (1)-(4) are where it differs from the
// Workdir rule it replaced (issue #375); the codex rows with options before
// `exec` pin that a headless `codex exec` stays out however it is spelled.
func TestMatchInteractiveSession(t *testing.T) {
	cases := map[string]ID{
		"codex":                             Codex,
		"/usr/local/bin/codex --model g5":   Codex,
		"CODEX":                             "",
		"codex resume":                      Codex,
		"codex fork":                        Codex,
		"claude":                            Claude,
		"claude --model opus":               Claude,
		"claude -p":                         "",
		"claude --print":                    "",
		"claude --model opus -p hi":         "",
		"codex exec":                        "",
		"codex exec fix it":                 "",
		"codex --model x exec":              "",
		"codex -m x exec":                   "",
		"codex --model=x exec":              "",
		"codex -c k=v exec":                 "",
		"codex --config k=v exec":           "",
		"codex -C /tmp/sample-project exec": "",
		"codex --full-auto exec":            "",
		"codex --search -m x -c k=v exec":   "",
		// (1) claude run by a script interpreter.
		"node /usr/lib/node_modules/@anthropic-ai/claude-code/cli.js": Claude,
		"bun /opt/claude/cli.js": Claude,
		"deno claude":            Claude,
		"node /usr/lib/node_modules/@anthropic-ai/claude-code/cli.js -p": "",
		// (2) codex subcommands that open no session.
		"codex e":           "",
		"codex review":      "",
		"codex login":       "",
		"codex mcp-server":  "",
		"codex app-server":  "",
		"codex apply":       "",
		"codex -m x review": "",
		// (3) Claude Code whose program is not named claude.
		"claude-code": Claude,
		"/home/u/.local/share/claude/versions/2.1.3": Claude,
		// (4) exec that is not codex's first positional argument.
		"codex -p exec":          Codex,
		"codex --profile exec":   Codex,
		"codex fix the exec bug": Codex,
		"codex resume exec":      Codex,
		"codex -- exec":          Codex,
		// (5) -i/--image takes every value up to the next option, so what
		// follows its files is no subcommand (PR #418 review).
		"codex -i a.png review":             Codex,
		"codex -i a.png apply":              Codex,
		"codex -i a.png exec":               Codex,
		"codex --image a.png b.png exec":    Codex,
		"codex -i a.png -- exec":            Codex,
		"codex -i a.png -m x exec":          "",
		"codex -i a.png --full-auto review": "",
		// An attached value is one value; whether codex reads more after it
		// is unverified, so these keep the Task rule's answer.
		"codex --image=a.png exec": "",
		"codex -ia.png review":     "",
		// A path component named claude makes the program Claude Code's,
		// as it does for the task board.
		"/opt/claude/bin/codex":             Claude,
		"codex-nightly":                     "",
		"gemini":                            "",
		"python worker.py":                  "",
		"vim /home/u/.claude/settings.json": "",
		"":                                  "",
	}
	assertInteractiveSessions(t, cases)
}

func TestMatchInteractiveSessionDevin(t *testing.T) {
	assertInteractiveSessions(t, map[string]ID{
		"devin":                             Devin,
		"devin fix the failing tests":       Devin,
		"devin --resume persistent-boursin": Devin,
		"devin -p hi":                       "",
		"devin --print":                     "",
		"devin acp":                         "",
		"devin connect ABC123":              "",
		"devin worker start":                "",
		"devin list":                        "",
	})
}

func assertInteractiveSessions(t *testing.T, cases map[string]ID) {
	t.Helper()
	for command, want := range cases {
		d, ok := MatchInteractiveSession(command)
		assert.Equal(t, want != "", ok, command)
		assert.Equal(t, want, d.ID, command)
	}
}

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
		"node":                                                        false,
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

func TestCodexCommands(t *testing.T) {
	cases := []struct {
		command, subcommand  string
		program, interactive bool
	}{
		{"codex", "", true, true},
		{"/usr/local/bin/Codex --model gpt-5", "", false, false},
		{"codex fix the exec bug", "fix", true, true},
		{"codex -m exec", "", true, true},
		{"codex --profile review resume", "resume", true, true},
		{"codex resume abc", "resume", true, true},
		{"codex fork abc", "fork", true, true},
		{"codex exec ls", "exec", true, false},
		{"codex e ls", "e", true, false},
		{"codex -c k=v app-server", "app-server", true, false},
		{"codex mcp-server", "mcp-server", true, false},
		{"codex --full-auto exec", "exec", true, false},
		{"codex -- exec", "", true, true},
		{"codex brand-new-subcommand", "brand-new-subcommand", true, true},
		{"codex-nightly", "", false, false},
		{"python codex", "", false, false},
		{"", "", false, false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.program, IsCodexProgram(tc.command, ""), "program %q", tc.command)
		assert.Equal(t, tc.interactive, IsInteractiveCodex(tc.command, ""), "interactive %q", tc.command)
		if tc.program {
			assert.Equal(t, tc.subcommand, CodexSubcommand(tc.command, ""), "subcommand %q", tc.command)
		}
	}
}

// Codex's desktop application helpers are not the CLI, while a CLI below a
// path with spaces is found from its executable path. The argument list is
// what remains after that whole path, so exec is still a headless subcommand.
func TestCodexProcessExecutablePathWithSpaces(t *testing.T) {
	const (
		aperitif = "/Applications/ChatGPT.app/Contents/Frameworks/" +
			"Codex Framework.framework/Versions/A/Helpers/Codex (Aperitif).app/Contents/MacOS/Codex (Aperitif)"
		computerUse = "/Applications/ChatGPT.app/Contents/Frameworks/" +
			"Codex Computer Use.app/Contents/MacOS/SkyComputerUseService"
		spacedCLI = "/Users/demo/home dir with spaces/.local/bin/codex"
	)
	cases := []struct {
		name        string
		command     string
		executable  string
		subcommand  string
		argv        []string
		process     bool
		interactive bool
	}{
		{name: "desktop helper is not the CLI", command: aperitif + " --type=utility", executable: aperitif},
		{name: "computer-use helper is not the CLI", command: computerUse, executable: computerUse},
		{name: "CLI below a home directory with spaces", command: spacedCLI + " --yolo", executable: spacedCLI,
			process: true, interactive: true},
		{name: "exec after the spaced executable is headless", command: spacedCLI + " exec fix it", executable: spacedCLI,
			subcommand: "exec", process: true},
		{name: "inconsistent basename-only value does not guess", command: spacedCLI + " exec fix it", executable: "codex",
			process: true},
		{
			name:       "Linux symlink below a spaced argv0 keeps exec headless",
			command:    "/home/demo/codex projects/bin/codex exec fix-it",
			executable: "/opt/codex/bin/codex",
			argv:       []string{"/home/demo/codex projects/bin/codex", "exec", "fix-it"},
			subcommand: "exec",
			process:    true,
		},
		{
			name:       "the same symlink fails closed without exact argv",
			command:    "/home/demo/codex projects/bin/codex exec fix-it",
			executable: "/opt/codex/bin/codex",
			process:    true,
		},
		{
			name:       "a basename inside an argument is not argv0",
			command:    "/opt/bin/cx /tmp/codex exec fix-it",
			executable: "/opt/codex/bin/codex",
			process:    true,
		},
		{
			name:    "upper-case executable is not the lower-case CLI",
			command: "/usr/local/bin/Codex", executable: "/usr/local/bin/Codex",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.process, IsCodexProgram(tc.command, tc.executable, tc.argv), "process")
			assert.Equal(t, tc.interactive, IsInteractiveCodex(tc.command, tc.executable, tc.argv), "interactive")
			if tc.process {
				assert.Equal(t, tc.subcommand, CodexSubcommand(tc.command, tc.executable, tc.argv), "subcommand")
			}
		})
	}
}

type invocationSpellingCase struct {
	name       string
	command    string
	executable string
	program    string
	argv       []string
	args       []string
	known      bool
}

func executableSpellingCases(desktopCLI, symlinkedCodex string) []invocationSpellingCase {
	return []invocationSpellingCase{
		{
			name: "exact executable with spaces", command: desktopCLI + " -p hello", executable: desktopCLI,
			program: desktopCLI, args: []string{"-p", "hello"}, known: true,
		},
		{
			name:       "bare argv0 of a resolved executable fails closed",
			command:    "claude -p hello",
			executable: "/usr/local/libexec/claude",
			program:    "/usr/local/libexec/claude",
		},
		{
			name:       "exact argv resolves a spaced symlink spelling",
			command:    symlinkedCodex + " exec fix-it",
			executable: "/opt/codex/bin/codex",
			argv:       []string{symlinkedCodex, "exec", "fix-it"},
			program:    "/opt/codex/bin/codex",
			args:       []string{"exec", "fix-it"},
			known:      true,
		},
		{
			name:    "exact argv supplies the program when executable is unreadable",
			command: desktopCLI + " --verbose",
			argv:    []string{desktopCLI, "--verbose"},
			program: desktopCLI,
			args:    []string{"--verbose"},
			known:   true,
		},
		{
			name: "argv0 reported on macOS is stripped exactly", command: "claude -p hello", executable: "claude",
			program: "claude", args: []string{"-p", "hello"}, known: true,
		},
		{
			name:       "different argv0 leaves arguments unknown",
			command:    "/Users/demo/home dir/bin/not-claude exec",
			executable: "/usr/local/bin/claude",
			program:    "/usr/local/bin/claude",
		},
		{
			name: "legacy output keeps the field fallback", command: "claude -p hello",
			program: "claude", args: []string{"-p", "hello"}, known: true,
		},
	}
}

// The executable path is authoritative even when argv[0] spells it through a
// link. Linux collection supplies exact argv for that case; without it a
// spelling that cannot be stripped exactly leaves the arguments unknown rather
// than guessing a boundary inside a path with spaces.
func TestSplitInvocationExecutableSpellings(t *testing.T) {
	const desktopCLI = "/Users/demo/Library/Application Support/Claude/claude-code-fixed/a/" +
		"claude.app/Contents/MacOS/claude"
	const symlinkedCodex = "/home/demo/codex projects/bin/codex"
	for _, tc := range executableSpellingCases(desktopCLI, symlinkedCodex) {
		t.Run(tc.name, func(t *testing.T) {
			program, args, known := splitInvocation(tc.command, tc.executable, tc.argv)
			assert.Equal(t, tc.program, program)
			assert.Equal(t, tc.args, args)
			assert.Equal(t, tc.known, known)
		})
	}
}

type devinInteractiveCase struct {
	name        string
	command     string
	interactive bool
}

func assertDevinInteractive(t *testing.T, cases []devinInteractiveCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.interactive, IsInteractiveDevin(tc.command, ""), tc.command)
		})
	}
}

func TestDevinProgram(t *testing.T) {
	assert.Equal(t, "devin 3000.17.20", devinVerified)
	cases := map[string]bool{
		"devin":                                true,
		"devin --version":                      true,
		"/usr/local/bin/devin --model opus":    true,
		"/usr/local/bin/DEVIN":                 true,
		"devin-nightly":                        false,
		"devinctl":                             false,
		"python /workspace/user/project/devin": false,
		"vim /workspace/user/project/devin":    false,
		"":                                     false,
		"   ":                                  false,
	}
	for command, want := range cases {
		assert.Equal(t, want, IsDevinProgram(command, ""), command)
	}
}

func TestInteractiveRulesFailClosedWhenTheExecutableSpellingDoesNotMatch(t *testing.T) {
	const (
		devinLink   = "/home/demo/devin projects/bin/devin"
		devinTarget = "/opt/devin/bin/devin"
	)
	assert.True(t, IsDevinProgram(devinLink+" list", devinTarget), "the resolved executable still identifies the program")
	assert.False(t, IsInteractiveDevin(devinLink+" list", devinTarget), "the rendered boundary is ambiguous")
	assert.False(t,
		IsInteractiveDevin(devinLink+" list", devinTarget, []string{devinLink, "list"}),
		"exact argv keeps list non-interactive")
	assert.True(t,
		IsInteractiveDevin(devinLink, devinTarget, []string{devinLink}),
		"exact argv keeps a promptless session interactive")
	assert.False(t,
		IsInteractiveClaude("claude -p hello", "/usr/local/libexec/claude"),
		"a bare argv0 is not stripped from a resolved Claude")
}

func TestIsInteractiveDevinInteractiveForms(t *testing.T) {
	assertDevinInteractive(t, []devinInteractiveCase{
		{"not the program", "devin-nightly", false},
		{"devin only as an argument", "python /workspace/user/project/devin", false},
		{"empty", "", false},
		{"plain", "devin", true},
		{"initial prompt", "devin fix the failing tests", true},
		{"unknown positional is a prompt", "devin brand-new-subcommand", true},
		{"unknown flag", "devin --future-flag", true},
		{"unknown short flag", "devin -x", true},
		{"cloud session", "devin --cloud", true},
		{"continue", "devin --continue", true},
		{"continue short", "devin -c", true},
		{"subcommand after a positional", "devin fix list", false},
		{"subcommand prefix is a prompt", "devin liste", true},
	})
}

func TestIsInteractiveDevinNonInteractiveFlags(t *testing.T) {
	assertDevinInteractive(t, []devinInteractiveCase{
		{"print short", "devin -p hi", false},
		{"print short without a prompt", "devin -p", false},
		{"print short attached", "devin -p=hi", false},
		{"print short attached empty", "devin -p=", false},
		{"print short attached without equals", "devin -phi", false},
		{"print clustered after continue", "devin -cp", false},
		{"print before clustered resume text", "devin -pr", false},
		{"help clustered after continue", "devin -ch", false},
		{"version clustered after continue", "devin -cV", false},
		{"resume cluster consumes print-shaped text", "devin -rp", true},
		{"continue resume cluster opens the picker", "devin -cr", true},
		{"print long", "devin --print hi", false},
		{"print long without a prompt", "devin --print", false},
		{"print long attached", "devin --print=hi", false},
		{"print long attached empty", "devin --print=", false},
		{"print after a prompt", "devin fix -p", false},
		{"print before separator", "devin -p -- list", false},
		{"help short", "devin -h", false},
		{"help long", "devin --help", false},
		{"version short", "devin -V", false},
		{"version long", "devin --version", false},
		{"version after an option value", "devin --model opus --version", false},
	})
}

func TestIsInteractiveDevinSeparator(t *testing.T) {
	assertDevinInteractive(t, []devinInteractiveCase{
		{"separator alone", "devin --", true},
		{"subcommand after separator is prompt text", "devin -- list", true},
		{"print after separator is prompt text", "devin -- -p", true},
		{"daemon after separator is prompt text", "devin -- daemon", true},
		{"subcommand before separator", "devin list -- json", false},
		{"option value before separator", "devin --model opus -- list", true},
		{"print flag where a required option's value would be", "devin --model -p", false},
	})
}

func TestIsInteractiveDevinResume(t *testing.T) {
	assertDevinInteractive(t, []devinInteractiveCase{
		{"resume opens the picker", "devin --resume", true},
		{"resume short opens the picker", "devin -r", true},
		{"resume value", "devin --resume abc123", true},
		{"resume short value", "devin -r abc123", true},
		{"resume attached value", "devin --resume=abc123", true},
		{"resume attached subcommand-shaped value", "devin --resume=list", true},
		{"resume short attached value", "devin -r=abc123", true},
		{"subcommand-shaped resume value is the subcommand", "devin --resume list", false},
		{"subcommand-shaped short-resume value is the subcommand", "devin -r list", false},
		{"attached resume leaves a subcommand", "devin --resume=abc123 list", false},
		{"attached short resume leaves a subcommand", "devin -r=abc123 list", false},
		{"resume does not consume a flag", "devin --resume -p", false},
		{"resume before separator", "devin --resume -- list", true},
	})
}

func TestIsInteractiveDevinExportAndWorkspaceTrust(t *testing.T) {
	assertDevinInteractive(t, []devinInteractiveCase{
		{"export without a path", "devin --export", true},
		{"export path", "devin --export out.json", true},
		{"subcommand-shaped export path is the subcommand", "devin --export list", false},
		{"attached export leaves a subcommand", "devin --export=out.json list", false},
		{"export before separator", "devin --export -- fix tests", true},
		{"export does not consume a flag", "devin --export --print", false},
		{"workspace trust without a value", "devin --respect-workspace-trust", true},
		{"workspace trust value", "devin --respect-workspace-trust false", true},
		{"subcommand-shaped workspace-trust value is the subcommand", "devin --respect-workspace-trust list", false},
		{"attached workspace trust leaves a subcommand", "devin --respect-workspace-trust=false list", false},
		{"workspace trust before separator", "devin --respect-workspace-trust -- list", true},
	})
}

func TestIsInteractiveDevinValueOptions(t *testing.T) {
	var cases []devinInteractiveCase
	for _, option := range strings.Fields("--prompt-file --config --permission-mode --process-model --model --verbosity") {
		cases = append(cases,
			devinInteractiveCase{
				name: option + " does not consume a subcommand", command: "devin " + option + " list",
				interactive: false,
			},
			devinInteractiveCase{
				name: option + " skips its value before a subcommand", command: "devin " + option + " value list",
				interactive: false,
			},
			devinInteractiveCase{
				name: option + " attached value leaves a subcommand", command: "devin " + option + "=value list",
				interactive: false,
			},
		)
	}
	assertDevinInteractive(t, cases)
}

func TestIsInteractiveDevinNonInteractiveSubcommands(t *testing.T) {
	subcommands := strings.Fields(
		"list ls rm cloud ssh forward desktop mcp rules skills " +
			"plugins models sandbox setup auth migrate completion doctor update " +
			"uninstall version acp daemon connect worker help",
	)
	var cases []devinInteractiveCase
	for _, subcommand := range subcommands {
		cases = append(cases, devinInteractiveCase{
			name: "subcommand " + subcommand, command: "devin " + subcommand, interactive: false,
		})
	}
	cases = append(cases,
		devinInteractiveCase{"value option before subcommand", "devin --model opus list", false},
		devinInteractiveCase{"attached value option before subcommand", "devin --model=opus list", false},
		devinInteractiveCase{"subcommand with its own arguments", "devin mcp add server", false},
	)
	assertDevinInteractive(t, cases)
}

// The task rules registered for claude, codex and devin are the predicates above,
// so the task board and the registry cannot disagree.
func TestTaskRules(t *testing.T) {
	claude, ok := Lookup(Claude)
	require.True(t, ok)
	require.NotNil(t, claude.Detection.Task)
	assert.True(t, claude.Detection.Task.Process("claude -p", ""))
	assert.False(t, claude.Detection.Task.Interactive("claude -p", ""))
	assert.True(t, claude.Detection.Task.Interactive("claude", ""))

	codex, ok := Lookup(Codex)
	require.True(t, ok)
	require.NotNil(t, codex.Detection.Task)
	assert.True(t, codex.Detection.Task.Process("codex exec", ""))
	assert.False(t, codex.Detection.Task.Interactive("codex exec", ""))
	assert.True(t, codex.Detection.Task.Interactive("codex", ""))

	devin, ok := Lookup(Devin)
	require.True(t, ok)
	require.NotNil(t, devin.Detection.Task)
	assert.True(t, devin.Detection.Task.Process("devin -p hi", ""))
	assert.False(t, devin.Detection.Task.Interactive("devin -p hi", ""))
	assert.True(t, devin.Detection.Task.Interactive("devin", ""))

	for _, id := range []ID{Cursor, Gemini, GrokBuild, OpenCode} {
		d, _ := Lookup(id)
		assert.Nil(t, d.Detection.Task, id)
	}
}

// Every rule records what it does with arguments it does not know, so the
// forward-compatibility stance is declared rather than implied.
func TestRegisteredUnknownArgsPolicies(t *testing.T) {
	for _, d := range All() {
		if r := d.Detection.Board; r != nil {
			assert.Equal(t, Accept, r.UnknownArgs, d.ID)
		}
		if d.Detection.Task != nil {
			assert.Equal(t, Accept, d.Detection.Task.UnknownArgs, d.ID)
		}
		if d.Detection.Board != nil {
			assert.Equal(t, boardDetectionVerified, d.Detection.Board.VerifiedWith, d.ID)
		}
	}
	codex, _ := Lookup(Codex)
	assert.Equal(t, "codex-cli 0.157.0", codex.Detection.Task.VerifiedWith)
	devin, _ := Lookup(Devin)
	require.NotNil(t, devin.Detection.Task)
	assert.Equal(t, devinVerified, devin.Detection.Task.VerifiedWith)
}

func TestSessionKey(t *testing.T) {
	cases := []struct {
		key   SessionKey
		valid bool
	}{
		{SessionKey{Agent: Claude, SessionID: "abc"}, true},
		{SessionKey{Host: "dev", Agent: Codex, SessionID: "abc"}, true},
		{SessionKey{Host: "dev", Agent: "unknown-agent", SessionID: "abc"}, true},
		{SessionKey{Agent: Claude}, false},
		{SessionKey{SessionID: "abc"}, false},
		{SessionKey{Agent: "Claude", SessionID: "abc"}, false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.valid, tc.key.Valid(), "%+v", tc.key)
	}

	local := SessionKey{Agent: Claude, SessionID: "s"}
	remote := SessionKey{Host: "dev", Agent: Claude, SessionID: "s"}
	other := SessionKey{Agent: Codex, SessionID: "s"}
	seen := map[SessionKey]bool{local: true}
	assert.True(t, seen[SessionKey{Agent: Claude, SessionID: "s"}])
	assert.False(t, seen[remote], "the same session ID on another host is another session")
	assert.False(t, seen[other], "the same session ID under another agent is another session")
}

func TestTaskRuleIsInteractive(t *testing.T) {
	no := func(string, string, ...[]string) bool { return false }
	assert.True(t, TaskRule{Process: anyProcess}.IsInteractive("x", ""), "nil Interactive: every process is a session")
	assert.False(t, TaskRule{Process: no}.IsInteractive("x", ""))
	assert.False(t, TaskRule{Process: anyProcess, Interactive: no}.IsInteractive("x", ""))
	assert.True(t, TaskRule{Process: no, Interactive: anyProcess}.IsInteractive("x", ""))
}

func TestCodexSubcommandOfEmptyCommand(t *testing.T) {
	assert.Equal(t, "", CodexSubcommand("", ""))
	assert.Equal(t, "", CodexSubcommand("   ", ""))
	assert.Equal(t, "", CodexSubcommand("codex", ""))
}
