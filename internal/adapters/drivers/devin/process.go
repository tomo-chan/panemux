package devin

import (
	"strings"

	"panemux/internal/ports"
)

// AgentID is Devin CLI's stable registry ID and CLI name.
const AgentID = "devin"

const devinVerified = "devin 3000.17.20"

// The arguments that make a process a headless run rather than a session.
var devinHeadless = []string{"-p", "--print", "acp", "daemon", "connect", "worker"}

var devinNonInteractiveCommands = map[string]bool{
	"list": true, "ls": true, "rm": true, "cloud": true, "ssh": true, "forward": true,
	"desktop": true, "mcp": true, "rules": true, "skills": true, "plugins": true, "models": true,
	"sandbox": true, "setup": true, "auth": true, "migrate": true, "completion": true, "doctor": true,
	"update": true, "uninstall": true, "version": true, "acp": true, "daemon": true,
	"connect": true, "worker": true, "help": true,
}

func IsDevinProgram(command, executable string, exactArgv ...[]string) bool {
	program, _, _ := ports.SplitInvocation(command, executable, exactArgv...)
	return program != "" && strings.ToLower(fieldBase(program)) == AgentID
}

func fieldBase(program string) string {
	return program[strings.LastIndex(program, "/")+1:]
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
	_, devinArgs, argsKnown := ports.SplitInvocation(command, executable, exactArgv...)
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
	case "--print", "--help", "--version":
		return true
	}
	if strings.HasPrefix(arg, "--print=") {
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
