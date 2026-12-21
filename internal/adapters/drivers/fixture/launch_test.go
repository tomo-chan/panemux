//go:build panemux_fixture_agent

package fixture

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFixtureAgent_NewSession(t *testing.T) {
	id, tmuxSession, err := Driver{}.NewSession(bytes.NewReader(bytes.Repeat([]byte{1}, 16)))
	require.NoError(t, err)
	assert.Equal(t, "01010101-0101-4101-8101-010101010101", id)
	assert.Equal(t, "task-01010101", tmuxSession)

	_, _, err = Driver{}.NewSession(bytes.NewReader(nil))
	require.Error(t, err)
}

func TestFixtureAgent_LaunchIdentityAndCommand(t *testing.T) {
	assert.True(t, Driver{}.ValidNewSessionID("11111111-2222-4333-8444-555555555501"))
	for _, bad := range []string{"", "my-named-session", "a'b", "../x"} {
		assert.False(t, Driver{}.ValidNewSessionID(bad), "%q", bad)
	}
	assert.Empty(t, Driver{}.LaunchNote())
	assert.Empty(t, Driver{}.LaunchRefusals())
	assert.Contains(t, Driver{}.NewCommand(), `"--session-id=$3"`)
	assert.Contains(t, Driver{}.NewCommand(), `-- "$1"`)
}
