package agmsg

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

//efficacy:exempt documentation-only reference update; implementation behavior is unchanged
func TestTestedAgmsgVersionIsPinned(t *testing.T) {
	// The design requires a specific pinned, tested version rather than
	// "whatever is installed" — see docs/backend/agent-board/agmsg.md.
	assert.Regexp(t, `^\d+\.\d+\.\d+$`, TestedAgmsgVersion)
}

func newerAgmsgPatch(t *testing.T, offset int) string {
	t.Helper()
	release, ok := parseAgmsgRelease(TestedAgmsgVersion)
	require.True(t, ok)
	return fmt.Sprintf("%d.%d.%d", release.major, release.minor, release.patch+offset)
}
