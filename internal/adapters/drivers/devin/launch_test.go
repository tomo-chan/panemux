package devin

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Devin picks a new session's slug itself once it runs. A launch therefore
// has no session ID, only a random tmux session name; a resume accepts only
// Devin CLI's session-ID shape and gets a deterministic tmux session name
// from a hash of the slug, since the slug itself can be 128 characters long.
func TestLaunchAndResumeIdentity(t *testing.T) {
	id, tmuxSession, err := Driver{}.NewSession(bytes.NewReader([]byte{0x0f, 0x0e, 0x0d, 0x0c}))
	require.NoError(t, err)
	assert.Empty(t, id)
	assert.Equal(t, "task-0f0e0d0c", tmuxSession)
	_, _, err = Driver{}.NewSession(bytes.NewReader(nil))
	assert.Error(t, err)

	assert.True(t, Driver{}.ValidNewSessionID(""))
	assert.False(t, Driver{}.ValidNewSessionID(devinSessionA), "a new devin task cannot be pinned to a session ID")

	for _, id := range []string{"persistent-boursin", "abc123", "ABC_123-x", strings.Repeat("a", 128)} {
		assert.True(t, Driver{}.ValidResumeSessionID(id), id)
	}
	for _, id := range []string{
		"", "-leading", "_leading", "bad id", "bad;id", "bad/id", ".hidden", strings.Repeat("a", 129),
	} {
		assert.False(t, Driver{}.ValidResumeSessionID(id), id)
	}

	assert.Equal(t, "task-c810dc23", Driver{}.TmuxSessionFor("persistent-boursin"))
	assert.Equal(t, "task-6ca13d52", Driver{}.TmuxSessionFor("abc123"))
	assert.Len(t, Driver{}.TmuxSessionFor(strings.Repeat("a", 128)), 13)
	assert.Regexp(t, `^task-[0-9a-f]{8}$`, Driver{}.TmuxSessionFor(strings.Repeat("a", 128)))
}

func TestLaunchFragments(t *testing.T) {
	assert.Equal(t,
		"Devin CLI chooses its session ID once it has started its session, so the labels are recorded once devin "+
			"has started its session. If it stops at a start-up screen, open the task's pane to answer it.",
		Driver{}.LaunchNote())
	assert.Nil(t, Driver{}.LaunchRefusals())
	assert.Nil(t, Driver{}.ResumeRefusals())
	assert.Equal(t, `  run='cd -- "$4" || exit 1; exec "$2" -- "$1"'`, Driver{}.NewCommand())
	assert.Equal(t, `  resume='cd -- "$1" || exit 1; exec "$2" "--resume=$3"'`, Driver{}.ResumeCommand())
}
