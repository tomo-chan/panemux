package agmsg

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/agent"
)

func TestAdapterMapsRegisteredIDsToTransportTypes(t *testing.T) {
	types, err := boardTypesByID(agent.Registrations())
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"agy":                "antigravity",
		string(agent.Claude): "claude-code", string(agent.Codex): "codex", string(agent.Cursor): "cursor",
		string(agent.Devin): "devin", string(agent.Gemini): "gemini", string(agent.GrokBuild): "grok-build",
		string(agent.OpenCode): "opencode",
	}, types)
}
