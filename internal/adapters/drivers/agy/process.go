package agy

import (
	"strings"

	"panemux/internal/ports"
)

// AgentID is Antigravity CLI's stable registry ID and CLI name.
const AgentID = "agy"

const agyVerified = "interactive process rules checked 2026-12"

// agyBoardExcludes are the exact argv tokens that make a process a headless
// run or a non-interactive subcommand for Agent Board's token rule.
var agyBoardExcludes = []string{
	"-p", "--print", "--prompt",
	"acp", "agent", "agents", "changelog", "conversations", "help", "install",
	"mcp", "mic-serve", "models", "plugin", "plugins", "remote-control", "update", "usage",
}

var agyNonInteractiveCommands = map[string]bool{
	"acp": true, "agent": true, "agents": true, "changelog": true, "conversations": true,
	"help": true, "install": true, "mcp": true, "mic-serve": true, "models": true,
	"plugin": true, "plugins": true, "remote-control": true, "update": true, "usage": true,
}

// agyValueOptions take their value in the next argument. That value is skipped
// before headless flags and subcommands are recognized, so a conversation ID or
// model named like a subcommand cannot change the process's meaning.
var agyValueOptions = map[string]bool{
	"--add-dir": true, "--agent": true, "--conversation": true, "-r": true, "--resume": true,
	"--effort": true, "-i": true, "--prompt-interactive": true, "--input-format": true,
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
// agy session. Print-mode flags and non-interactive subcommands count only
// before "--" and outside the value of an option that takes one. Unknown
// arguments are accepted as a session so a newer interactive mode is not hidden.
func IsInteractiveAgy(command, executable string, exactArgv ...[]string) bool {
	if !IsAgyProgram(command, executable, exactArgv...) {
		return false
	}
	_, agyArgs, argsKnown := ports.SplitInvocation(command, executable, exactArgv...)
	if !argsKnown {
		return false
	}
	skipValue := false
	for _, arg := range agyArgs {
		switch {
		case skipValue:
			skipValue = false
		case arg == "--":
			return true
		case isAgyHeadlessFlag(arg) || agyNonInteractiveCommands[arg]:
			return false
		case agyValueOptions[arg]:
			skipValue = true
		}
	}
	return true
}

func isAgyHeadlessFlag(arg string) bool {
	switch arg {
	case "-p", "--print", "--prompt":
		return true
	}
	return strings.HasPrefix(arg, "-p=") ||
		strings.HasPrefix(arg, "--print=") || strings.HasPrefix(arg, "--prompt=")
}
