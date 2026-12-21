//go:build panemux_fixture_agent

package fixture

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFixtureAgent_ProcessRules(t *testing.T) {
	for _, tt := range []struct {
		command     string
		process     bool
		interactive bool
	}{
		{"panemux-fixture-agent", true, true},
		{"/workspace/user/bin/panemux-fixture-agent --session-id=abc", true, true},
		{"panemux-fixture-agent --print hello", true, false},
		{"panemux-fixture-agent-helper", false, false},
		{"panemux-fixture-agentx", false, false},
		{"sh -c panemux-fixture-agent", false, false},
	} {
		assert.Equal(t, tt.process, isFixtureProcess(tt.command, ""), tt.command)
		assert.Equal(t, tt.interactive, isInteractiveFixture(tt.command, ""), tt.command)
	}
}

func TestFixtureAgent_ProcessExactArguments(t *testing.T) {
	argv := []string{"/workspace/user/bin/panemux-fixture-agent", "--print"}
	assert.True(t, isFixtureProcess("mangled", "", argv))
	assert.False(t, isInteractiveFixture("mangled", "", argv))
	assert.False(t, isFixtureProcess("mangled", "/usr/bin/other", argv))
}
