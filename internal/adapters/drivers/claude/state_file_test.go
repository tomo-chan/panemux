package claude

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"panemux/internal/ports"
	"panemux/internal/session"
)

// The parser's known problems use the collection port's vocabulary; a
// problem a future parser adds is passed through rather than hidden.
func TestStateFileProblemReason(t *testing.T) {
	assert.Equal(t, ports.StateFileNotJSON, stateFileProblemReason(session.ClaudeStateNotJSON))
	assert.Equal(t, ports.StateFileInvalidPID, stateFileProblemReason(session.ClaudeStateInvalidPID))
	assert.Equal(t, ports.StateFileInvalidSessionID, stateFileProblemReason(session.ClaudeStateInvalidSessionID))
	assert.Equal(t, "future_problem", stateFileProblemReason(session.ClaudeStateProblem("future_problem")))
}
