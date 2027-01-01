package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPaneLegacyMigrationDoesNotRecommendDeprecatedMode(t *testing.T) {
	err := rejectRemovedLegacyPaneSettings([]byte("panes:\n  - id: pane-a\n    agent_board:\n      enabled: true\n"))
	require.ErrorContains(t, err, "agent_board")
	require.NotContains(t, err.Error(), "agent_board.mode")
}
