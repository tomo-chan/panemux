package claude

import (
	"path/filepath"
	"slices"
	"strings"

	"panemux/internal/ports"
)

// AgentID is Claude Code's stable registry ID and CLI name.
const AgentID = "claude"

// claudeCodeName is the npm package's path component, also the agent's alias.
const claudeCodeName = "claude-code"

// The arguments that make a process a headless run rather than a session.
var claudeHeadless = []string{"-p", "--print"}

// claudeAliases are the other names of Claude Code: the npm package installs
// it under a claude-code directory.
var claudeAliases = []string{claudeCodeName}

// IsClaudeProcess reports whether a `ps` command line is a Claude Code
// process: the executable itself, or the script a node, bun or deno
// interpreter runs, has a path component named exactly claude or claude-code.
// Only the program and its first script argument are looked at, so a process
// that merely has a file under ~/.claude or cli.js as a later argument does
// not pass for one.
func IsClaudeProcess(command, executable string, exactArgv ...[]string) bool {
	program, args, _ := ports.SplitInvocation(command, executable, exactArgv...)
	if program == "" {
		return false
	}
	if namesClaude(program) {
		return true
	}
	if !scriptInterpreters[strings.ToLower(filepath.Base(program))] {
		return false
	}
	return len(args) > 0 && namesClaude(args[0])
}

// nodeInterpreter is the interpreter Claude Code's npm script is usually run
// with. It is a constant because goconst counts the package's occurrences of
// the literal, tests included, against the one use here.
const nodeInterpreter = "node"

var scriptInterpreters = map[string]bool{nodeInterpreter: true, "bun": true, "deno": true}

func namesClaude(program string) bool {
	for _, part := range strings.Split(program, "/") {
		if part == AgentID || slices.Contains(claudeAliases, part) {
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
	_, args, argsKnown := ports.SplitInvocation(command, executable, exactArgv...)
	if !argsKnown {
		return false
	}
	for _, field := range args {
		if field == "-p" || field == "--print" {
			return false
		}
	}
	return true
}
