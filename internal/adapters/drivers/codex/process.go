package codex

import (
	"path/filepath"
	"strings"

	"panemux/internal/ports"
)

// AgentID is Codex's stable registry ID and CLI name.
const AgentID = "codex"

// codexVerified is the codex-cli release whose `codex --help` the codex
// subcommand and option tables below were taken from.
const codexVerified = "codex-cli 0.157.0"

// The argument that makes a process a headless run rather than a session.
// execSubcommand and appServerSubcommand are codex's non-interactive
// subcommands the collection and the tests also name; they are constants
// because goconst counts the package's occurrences of each literal, tests
// included, against the uses here.
const (
	execSubcommand      = "exec"
	appServerSubcommand = "app-server"
)

var codexHeadless = []string{execSubcommand}

// codexNonInteractiveCommands are codex-cli's subcommands that do not open
// an interactive session, from `codex --help` of codex-cli 0.157.0, plus
// mcp-server from earlier releases. With no subcommand codex opens the TUI
// (the first positional argument is then a prompt), and `resume` and `fork`
// reopen an interactive session, so neither appears here.
var codexNonInteractiveCommands = map[string]bool{
	"agents": true, execSubcommand: true, "e": true, "review": true, "login": true, "logout": true,
	"mcp": true, "mcp-server": true, "plugin": true, appServerSubcommand: true, "remote-control": true,
	"completion": true, "update": true, "doctor": true, "sandbox": true, "debug": true,
	"apply": true, "a": true, "queue": true, "archive": true, "delete": true,
	"migrate-rollouts": true, "unarchive": true, "cloud": true, "exec-server": true,
	"features": true, "help": true,
}

// codexValueOptions are the top-level options of codex-cli 0.157.0 that take
// a value in the next argument, so the value is not mistaken for a subcommand.
var codexValueOptions = map[string]bool{
	"-c": true, "--config": true, "--enable": true, "--disable": true, "--remote": true,
	"--remote-auth-token-env": true, "-i": true, "--image": true, "-m": true, "--model": true,
	"--local-provider": true, "-p": true, "--profile": true, "-s": true, "--sandbox": true,
	"-C": true, "--cd": true, "--add-dir": true, "-a": true, "--ask-for-approval": true,
}

// IsInteractiveCodex reports whether a `ps` command line is an interactive
// codex session: the executable's base name is exactly codex, and the first
// positional argument is not a non-interactive subcommand. Only that argument
// is looked at, so a prompt that happens to contain "exec" is still a
// session.
func IsInteractiveCodex(command, executable string, exactArgv ...[]string) bool {
	program, args, argsKnown := ports.SplitInvocation(command, executable, exactArgv...)
	if filepath.Base(program) != AgentID || !argsKnown {
		return false
	}
	return !codexNonInteractiveCommands[firstCodexPositional(args)]
}

// codexMultiValueOptions take every argument up to the next option as their
// values (`-i, --image <FILE>...`; confirmed against codex-cli 0.160.0 in the
// PR #418 review), so `codex -i a.png review` is a session with an image, not
// a review. An attached value (`--image=a.png`, `-ia.png`) is read as one
// value: whether codex takes more after it is unverified.
var codexMultiValueOptions = map[string]bool{"-i": true, "--image": true}

// firstCodexPositional is codex's first positional argument — its
// subcommand, or a prompt — with the values of options skipped; "" when
// there is none or it follows "--".
func firstCodexPositional(args []string) string {
	skipValue, skipValues := false, false
	for _, arg := range args {
		switch {
		case skipValue:
			skipValue = false
		case arg == "--":
			return ""
		case strings.HasPrefix(arg, "-"):
			skipValue = codexValueOptions[arg]
			skipValues = codexMultiValueOptions[arg]
		case skipValues:
		default:
			return arg
		}
	}
	return ""
}

// IsCodexProgram is any codex process, interactive or not.
func IsCodexProgram(command, executable string, exactArgv ...[]string) bool {
	program, _, _ := ports.SplitInvocation(command, executable, exactArgv...)
	return program != "" && fieldBase(program) == AgentID
}

func fieldBase(program string) string {
	return program[strings.LastIndex(program, "/")+1:]
}

// CodexSubcommand is the first positional argument of a codex command line —
// its subcommand, or a prompt — with option values skipped; "" when there is
// none.
func CodexSubcommand(command, executable string, exactArgv ...[]string) string {
	program, args, argsKnown := ports.SplitInvocation(command, executable, exactArgv...)
	if program == "" || !argsKnown {
		return ""
	}
	return firstCodexPositional(args)
}
