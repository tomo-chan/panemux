package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"

	agydriver "panemux/internal/adapters/drivers/agy"
	claudedriver "panemux/internal/adapters/drivers/claude"
	codexdriver "panemux/internal/adapters/drivers/codex"
	devindriver "panemux/internal/adapters/drivers/devin"
	"panemux/internal/agent"

	"github.com/stretchr/testify/assert"
)

// Each agent's summarizer version is made from what that agent's summarizer
// is given besides the excerpt: for Claude the instruction, the system
// prompt and the model (issue #353), for Antigravity CLI the instruction and
// model, and for Codex and Devin the instruction.
func TestSummarizerVersion_FollowsTheAgentsInstruction(t *testing.T) {
	version := func(agent, instruction string) string {
		sum := sha256.Sum256(fmt.Appendf(nil, "%d\x00%s\x00%s\x00%s",
			summaryPipelineVersion, agent, instruction, summarySchema))
		return hex.EncodeToString(sum[:])
	}
	agyID := string(agent.ID("agy"))
	assert.Equal(t, version(agyID, agydriver.Driver{}.RunnerVersion()), summaryPlan.summarizerVersion(agyID))
	assert.Equal(t,
		version(AgentClaude, claudedriver.Driver{}.RunnerVersion()),
		summaryPlan.summarizerVersion(AgentClaude),
	)
	assert.Equal(t, version(AgentCodex, codexdriver.Driver{}.RunnerVersion()), summaryPlan.summarizerVersion(AgentCodex))
	assert.Equal(t, version(AgentDevin, devindriver.Driver{}.RunnerVersion()), summaryPlan.summarizerVersion(AgentDevin))
}

// A summary is made only for an agent with a summary adapter, by its ID.
func TestSummarizableAgentsAreTheSummaryAgents(t *testing.T) {
	for _, d := range agent.All() {
		assert.Equal(t, d.Has(agent.Summary), summaryPlan.summarizable(string(d.ID), summarySessionID), "agent %s", d.ID)
	}
	assert.False(t, summaryPlan.summarizable("vim", "s10"), "an unregistered agent")
	assert.False(t, summaryPlan.summarizable("claude-code", "s10"), "an alias is not the ID a summary carries")
}
