package agy

import (
	"strings"

	"panemux/internal/ports"
)

// AgentID is Antigravity CLI's stable registry ID and CLI name.
const AgentID = "agy"

const agyVerified = "interactive process rules checked 2026-12"

var agyHeadlessFlags = []string{"-p", "--print", "--prompt"}

var agyNonInteractiveSubcommands = []string{
	"acp", "agent", "agents", "changelog", "conversations", "help", "install", "login", "logout",
	"mcp", "mic-serve", "models", "plugin", "plugins", "remote-control", "server", "update", "usage",
}

var agyNonInteractiveCommands = func() map[string]bool {
	set := make(map[string]bool, len(agyNonInteractiveSubcommands))
	for _, subcommand := range agyNonInteractiveSubcommands {
		set[subcommand] = true
	}
	return set
}()

// agyValueOptions take their value in the next argument. That value is skipped
// before headless flags and subcommands are recognized, so a conversation ID or
// model named like a subcommand cannot change the process's meaning.
var agyValueOptions = map[string]bool{
	"--add-dir": true, "--agent": true, "--conversation": true, "-r": true, "--resume": true,
	"--effort": true, "--hub-port": true, "-i": true, "--prompt-interactive": true, "--input-format": true,
	"--json-schema": true, "--log-file": true, "--mode": true, "--model": true,
	"--output-format": true, "--print-timeout": true, "--project": true, "--settings": true,
}

// IsAgyProgram is any agy process, interactive or not. Versioned or otherwise
// suffixed binaries follow the same agy-* rule Agent Board uses; the names are
// case-sensitive so a desktop application or uppercase lookalike is not the CLI.
func IsAgyProgram(command, executable string, exactArgv ...[]string) bool {
	program, _, _ := ports.SplitInvocation(command, executable, exactArgv...)
	return program != "" && isAgyName(fieldBase(program))
}

func isAgyName(name string) bool {
	return name == AgentID || strings.HasPrefix(name, AgentID+"-")
}

func fieldBase(program string) string {
	return program[strings.LastIndex(program, "/")+1:]
}

// IsInteractiveAgy reports whether a process command line is an interactive
// agy session. Print-mode flags count only before "--" and outside the value
// of an option that takes one. Only the root command's first positional
// argument is judged as its subcommand; later positional arguments belong to
// that subcommand. "--" ends option parsing rather than starting prompt text:
// when no positional argument preceded it, the first positional argument after
// it is still judged, and a flag-shaped positional argument fails closed.
// Unknown arguments are accepted as a session so a newer interactive mode is
// not hidden.
func IsInteractiveAgy(command, executable string, exactArgv ...[]string) bool {
	if !IsAgyProgram(command, executable, exactArgv...) {
		return false
	}
	_, agyArgs, argsKnown := ports.SplitInvocation(command, executable, exactArgv...)
	if !argsKnown {
		return false
	}
	skipValue := false
	optionsDone := false
	positionalSeen := false
	for _, arg := range agyArgs {
		switch {
		case skipValue:
			skipValue = false
		case !optionsDone && arg == "--":
			optionsDone = true
		case !optionsDone && isAgyHeadlessFlag(arg):
			return false
		case !optionsDone && agyValueOptions[canonicalAgyValueOption(arg)]:
			skipValue = true
		case !optionsDone && strings.HasPrefix(arg, "-"):
			// An unknown option does not hide a session under the accept policy.
		case !positionalSeen:
			positionalSeen = true
			if agyNonInteractiveCommands[arg] || optionsDone && strings.HasPrefix(arg, "-") {
				return false
			}
		}
	}
	return true
}

func canonicalAgyValueOption(arg string) string {
	if len(arg) > 2 && strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") {
		return "-" + arg
	}
	return arg
}

func isAgyHeadlessFlag(arg string) bool {
	for _, flag := range agyHeadlessFlags {
		if arg == flag || strings.HasPrefix(arg, flag+"=") {
			return true
		}
	}
	return false
}
