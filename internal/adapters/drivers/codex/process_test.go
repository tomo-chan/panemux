package codex

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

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
		{"codex exec ls", execSubcommand, true, false},
		{"codex e ls", "e", true, false},
		{"codex -c k=v app-server", appServerSubcommand, true, false},
		{"codex mcp-server", "mcp-server", true, false},
		{"codex --full-auto exec", execSubcommand, true, false},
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
			subcommand: execSubcommand, process: true},
		{name: "inconsistent basename-only value does not guess", command: spacedCLI + " exec fix it", executable: "codex",
			process: true},
		{
			name:       "Linux symlink below a spaced argv0 keeps exec headless",
			command:    "/home/demo/codex projects/bin/codex exec fix-it",
			executable: "/opt/codex/bin/codex",
			argv:       []string{"/home/demo/codex projects/bin/codex", execSubcommand, "fix-it"},
			subcommand: execSubcommand,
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

func TestCodexSubcommandOfEmptyCommand(t *testing.T) {
	assert.Equal(t, "", CodexSubcommand("", ""))
	assert.Equal(t, "", CodexSubcommand("   ", ""))
	assert.Equal(t, "", CodexSubcommand("codex", ""))
}
