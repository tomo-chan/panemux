package agent

import (
	"path/filepath"
	"slices"
	"strings"
)

// claudeAliases are the other names of Claude Code: the npm package installs
// it under a claude-code directory.
var claudeAliases = []string{claudeCodeName}

const (
	claudeCodeName         = "claude-code"
	claudeCodeScriptSuffix = "/@anthropic-ai/claude-code/cli.js"
	nodeInterpreter        = "node"
	printFlag              = "--print"
	codexExec              = "exec"
)

// The arguments that make a process a headless run rather than a session.
var (
	claudeHeadless = []string{"-p", printFlag}
	codexHeadless  = []string{codexExec}
	devinHeadless  = []string{"-p", printFlag, "acp", "daemon", "connect", "worker"}
)

// codexVerified is the codex-cli release whose `codex --help` the codex
// subcommand and option tables below were taken from.
const codexVerified = "codex-cli 0.157.0"
const devinVerified = "devin 3000.17.20"

// IsClaudeProcess reports whether a `ps` command line is a Claude Code
// process: the executable itself, or the script a node, bun or deno
// interpreter runs, has a path component named exactly claude or claude-code.
// executable is the process's host-reported executable value (the resolved
// executable on Linux, argv[0] on macOS); when it is empty the first command
// field is the fallback for collection output that predates the executable
// rows. exactArgv is the host-collected exact argv when one is available.
// How Claude Code shows in `ps` depends on how it was installed: a native
// binary under .../claude/versions/<version>
// or named claude, or node running .../@anthropic-ai/claude-code/cli.js.
// Only the program is looked at, so a process that merely has a file under
// ~/.claude as an argument (an editor, `tail`, a hook) does not pass for one.
// The exact, case-sensitive comparison keeps a desktop application's Claude
// and Claude Helper executables from passing for the lower-case CLI.
func IsClaudeProcess(command, executable string, exactArgv ...[]string) bool {
	program, args, _ := splitInvocation(command, executable, exactArgv...)
	if program == "" {
		return false
	}
	if namesClaude(program) {
		return true
	}
	if !scriptInterpreters[strings.ToLower(filepath.Base(program))] {
		return false
	}
	if len(args) > 0 && namesClaude(args[0]) {
		return true
	}
	if len(exactArgv) > 0 && len(exactArgv[0]) > 0 && exactArgv[0][0] != "" {
		return false
	}
	return commandHasClaudeScript(command)
}

// commandHasClaudeScript recognizes the npm package's cli.js even when a
// space in the directory above it makes the rendered command's first script
// field only a prefix of that path. The suffix itself has no space, so its
// end is still a boundary in the rendered command.
func commandHasClaudeScript(command string) bool {
	at := strings.Index(command, claudeCodeScriptSuffix)
	if at < 0 {
		return false
	}
	end := at + len(claudeCodeScriptSuffix)
	return end == len(command) || command[end] == ' ' || command[end] == '\t'
}

// splitInvocation separates a process into the program whose executable
// value the host reported and its arguments. Exact argv, when Linux collection
// supplies it, needs no guessing: the executable value remains the program
// while argv[1:] is the argument vector. Without exact argv, command must
// begin with executable's whole spelling — spaces included — for the rendered
// arguments to be used. macOS reports argv[0] in that value, so this exact
// strip is the normal case there. An empty executable keeps the legacy first
// field boundary of output that predates executable rows. A different or
// symlinked spelling leaves the arguments unknown rather than searching for a
// basename that may occur in a directory component or positional argument.
func splitInvocation(command, executable string, exactArgv ...[]string) (string, []string, bool) {
	if len(exactArgv) > 0 && len(exactArgv[0]) > 0 && exactArgv[0][0] != "" {
		program := executable
		if program == "" {
			program = exactArgv[0][0]
		}
		return program, exactArgv[0][1:], true
	}
	command = strings.TrimLeft(command, " \t")
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return "", nil, false
	}
	program, args := fields[0], fields[1:]
	if executable == "" {
		return program, args, true
	}
	program = executable
	if rest, ok := stripExactProgram(command, executable); ok {
		return program, strings.Fields(rest), true
	}
	return program, nil, false
}

func stripExactProgram(command, program string) (string, bool) {
	if program == "" || !strings.HasPrefix(command, program) {
		return "", false
	}
	rest := strings.TrimPrefix(command, program)
	return rest, rest == "" || strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, "\t")
}

var scriptInterpreters = map[string]bool{nodeInterpreter: true, "bun": true, "deno": true}

func namesClaude(program string) bool {
	for _, part := range strings.Split(program, "/") {
		if part == string(Claude) || slices.Contains(claudeAliases, part) {
			return true
		}
	}
	return false
}

// IsInteractiveClaude is a claude process that is not `claude -p` /
// `claude --print`, which answer one prompt and exit.
func IsInteractiveClaude(command, executable string, exactArgv ...[]string) bool {
	if !IsClaudeProcess(command, executable, exactArgv...) {
		return false
	}
	_, args, argsKnown := splitInvocation(command, executable, exactArgv...)
	if !argsKnown {
		return false
	}
	for _, field := range args {
		if field == "-p" || field == printFlag {
			return false
		}
	}
	return true
}

// codexNonInteractiveCommands are codex-cli's subcommands that do not open
// an interactive session, from `codex --help` of codex-cli 0.157.0, plus
// mcp-server from earlier releases. With no subcommand codex opens the TUI
// (the first positional argument is then a prompt), and `resume` and `fork`
// reopen an interactive session, so neither appears here.
var codexNonInteractiveCommands = map[string]bool{
	"agents": true, codexExec: true, "e": true, "review": true, "login": true, "logout": true,
	"mcp": true, "mcp-server": true, "plugin": true, "app-server": true, "remote-control": true,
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
// session. executable falls back to argv[0] as in IsClaudeProcess, while
// exact argv is used verbatim when Linux collection supplies it.
func IsInteractiveCodex(command, executable string, exactArgv ...[]string) bool {
	program, args, argsKnown := splitInvocation(command, executable, exactArgv...)
	if filepath.Base(program) != string(Codex) || !argsKnown {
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
	program, _, _ := splitInvocation(command, executable, exactArgv...)
	return program != "" && fieldBase(program) == string(Codex)
}

func fieldBase(program string) string {
	return program[strings.LastIndex(program, "/")+1:]
}

// CodexSubcommand is the first positional argument of a codex command line —
// its subcommand, or a prompt — with option values skipped; "" when there is
// none.
func CodexSubcommand(command, executable string, exactArgv ...[]string) string {
	program, args, argsKnown := splitInvocation(command, executable, exactArgv...)
	if program == "" || !argsKnown {
		return ""
	}
	return firstCodexPositional(args)
}

var devinNonInteractiveCommands = map[string]bool{
	"list": true, "ls": true, "rm": true, "cloud": true, "ssh": true, "forward": true,
	"desktop": true, "mcp": true, "rules": true, "skills": true, "plugins": true, "models": true,
	"sandbox": true, "setup": true, "auth": true, "migrate": true, "completion": true, "doctor": true,
	"update": true, "uninstall": true, "version": true, "acp": true, "daemon": true,
	"connect": true, "worker": true, "help": true,
}

func IsDevinProgram(command, executable string, exactArgv ...[]string) bool {
	program, _, _ := splitInvocation(command, executable, exactArgv...)
	return program != "" && strings.ToLower(fieldBase(program)) == string(Devin)
}

// IsInteractiveDevin reports whether a `ps` command line is an interactive
// devin session. Devin CLI's parser recognizes a subcommand wherever it
// appears before "--" — even after a path or where a separate option value
// would be — while everything after "--" is prompt text. Unknown positional
// arguments are accepted as paths or a prompt, so they still count as a
// session.
func IsInteractiveDevin(command, executable string, exactArgv ...[]string) bool {
	if !IsDevinProgram(command, executable, exactArgv...) {
		return false
	}
	_, devinArgs, argsKnown := splitInvocation(command, executable, exactArgv...)
	if !argsKnown {
		return false
	}
	for _, arg := range devinArgs {
		if arg == "--" {
			break
		}
		if isDevinNonInteractiveFlag(arg) || devinNonInteractiveCommands[arg] {
			return false
		}
	}
	return true
}

func isDevinNonInteractiveFlag(arg string) bool {
	switch arg {
	case printFlag, "--help", "--version":
		return true
	}
	if strings.HasPrefix(arg, printFlag+"=") {
		return true
	}
	return devinNonInteractiveShort(arg)
}

// devinNonInteractiveShort reports whether a single-dash argument reaches
// print, help or version before resume. Devin CLI's parser clusters boolean
// short flags, while -p and -r take the rest of the argument as their value:
// "-cp" is print, "-pc" is print with the prompt "c", and "-rp" is resume
// with the session ID "p", not print.
func devinNonInteractiveShort(arg string) bool {
	if len(arg) < 2 || arg[0] != '-' || arg[1] == '-' {
		return false
	}
	for _, r := range arg[1:] {
		switch r {
		case 'p', 'h', 'V':
			return true
		case 'r':
			return false
		case 'c':
			continue
		default:
			return false
		}
	}
	return false
}
