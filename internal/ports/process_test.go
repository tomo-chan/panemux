package ports

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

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
			program, args, known := SplitInvocation(tc.command, tc.executable, tc.argv)
			assert.Equal(t, tc.program, program)
			assert.Equal(t, tc.args, args)
			assert.Equal(t, tc.known, known)
		})
	}
}
