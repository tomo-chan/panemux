package claude

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"panemux/internal/ports"
)

// The parser's known problems use the collection port's vocabulary; a
// problem a future parser adds is passed through rather than hidden.
func TestStateFileProblemReason(t *testing.T) {
	assert.Equal(t, ports.StateFileNotJSON, stateFileProblemReason(ClaudeStateNotJSON))
	assert.Equal(t, ports.StateFileInvalidPID, stateFileProblemReason(ClaudeStateInvalidPID))
	assert.Equal(t, ports.StateFileInvalidSessionID, stateFileProblemReason(ClaudeStateInvalidSessionID))
	assert.Equal(t, "future_problem", stateFileProblemReason(ClaudeStateProblem("future_problem")))
}
