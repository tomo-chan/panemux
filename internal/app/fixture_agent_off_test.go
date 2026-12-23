//go:build !panemux_fixture_agent

package app

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"panemux/internal/agent"
)

// fixtureSampleCommands and fixtureSummaryContractSamples are empty without
// the panemux_fixture_agent tag.
var (
	fixtureSampleCommands         []string
	fixtureSummaryContractSamples map[agent.ID]summaryContractSample
)

// A shipped build has no fixture agent adapters (issue #377).
func TestShippedBuild_HasNoFixtureAgentAdapters(t *testing.T) {
	assert.NotContains(t, collectScript, "panemux-fixture-agent")
	svc := newTestService(testOptions{})
	defer svc.Close()
	assert.Equal(t, []string{"agy", "claude", "codex", "devin"}, svc.LaunchAgents())
	assert.False(t, svc.CanLaunch("panemux-fixture-agent"))
	_, ok := summaryPlan.lookup("panemux-fixture-agent")
	assert.False(t, ok)
}
