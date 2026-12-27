package paneagents

import (
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

func TestNewestInteractiveAgentDescendantPID(t *testing.T) {
	processes := []ports.PaneProcess{
		{PID: 100, PPID: 1, Command: "/bin/zsh"},
		{PID: 110, PPID: 100, Command: "git status"},
		{PID: 120, PPID: 100, Command: "codex exec"},
		{PID: 130, PPID: 120, Command: "node helper"},
		{PID: 140, PPID: 100, Command: "claude"},
	}

	proc, _, ok := registryResolver().newestInteractiveAgentDescendant(processes, 100)
	require.True(t, ok)
	assert.Equal(t, 140, proc.PID)
}

func TestNewestInteractiveAgentDescendantPID_PrefersTheHigherPIDWhenTraversalSeesItFirst(t *testing.T) {
	processes := []ports.PaneProcess{
		{PID: 100, PPID: 1, Command: "/bin/zsh"},
		{PID: 120, PPID: 100, Command: "codex"},
		{PID: 140, PPID: 100, Command: "claude"},
	}

	proc, _, ok := registryResolver().newestInteractiveAgentDescendant(processes, 100)
	require.True(t, ok)
	assert.Equal(t, 140, proc.PID)
}

func TestNewestInteractiveAgentDescendantPID_NoAgent(t *testing.T) {
	processes := []ports.PaneProcess{
		{PID: 100, PPID: 1, Command: "/bin/zsh"},
		{PID: 110, PPID: 100, Command: "git status"},
	}

	proc, _, ok := registryResolver().newestInteractiveAgentDescendant(processes, 100)
	assert.False(t, ok)
	assert.Zero(t, proc.PID)
}

func TestNewestInteractiveAgentDescendantPID_IgnoresNonInteractiveAgents(t *testing.T) {
	processes := []ports.PaneProcess{
		{PID: 100, PPID: 1, Command: "/bin/zsh"},
		{PID: 120, PPID: 100, Command: "codex exec"},
		{PID: 130, PPID: 100, Command: "claude -p"},
		{PID: 140, PPID: 100, Command: "/usr/local/bin/codex"},
	}

	proc, _, ok := registryResolver().newestInteractiveAgentDescendant(processes, 100)
	require.True(t, ok)
	assert.Equal(t, 140, proc.PID)
}

func TestNewestInteractiveAgentDescendantPID_PrefersNewerChildOverInteractiveRoot(t *testing.T) {
	processes := []ports.PaneProcess{
		{PID: 100, PPID: 1, Command: "codex resume --last"},
		{PID: 140, PPID: 100, Command: "claude"},
		{PID: 150, PPID: 100, Command: "codex exec"},
		{PID: 160, PPID: 100, Command: "codex"},
	}

	proc, _, ok := registryResolver().newestInteractiveAgentDescendant(processes, 100)
	require.True(t, ok)
	assert.Equal(t, 160, proc.PID)
}

func TestDescendantPIDs(t *testing.T) {
	processes := []ports.PaneProcess{
		{PID: 110, PPID: 100, Command: "/bin/zsh"},
		{PID: 120, PPID: 110, Command: "codex"},
		{PID: 130, PPID: 120, Command: "node helper"},
	}

	ids := descendantPIDs(processes, 110)
	sort.Ints(ids)
	assert.Equal(t, []int{110, 120, 130}, ids)
}

func TestIsInteractiveAgentCommand(t *testing.T) {
	assert.True(t, registryResolver().isInteractiveAgentCommand("codex"))
	assert.True(t, registryResolver().isInteractiveAgentCommand("/usr/local/bin/codex --model gpt-5"))
	assert.True(t, registryResolver().isInteractiveAgentCommand("claude"))
	assert.False(t, registryResolver().isInteractiveAgentCommand("codex exec"))
	assert.False(t, registryResolver().isInteractiveAgentCommand("claude -p"))
	assert.False(t, registryResolver().isInteractiveAgentCommand("claude --print"))
	assert.False(t, registryResolver().isInteractiveAgentCommand("python worker.py"))
}
