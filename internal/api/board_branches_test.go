package api

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/homedir"
)

// defaultCommandHistoryFn resolves its path on every call rather than once at
// construction, so both of its failures reach a live request. Each names the
// step that failed, because "resolving the path" and "reading the file" are
// different problems for the operator: the first is an environment without a
// home directory, the second a file they can go and look at.
func TestDefaultCommandHistoryFnNamesWhichStepFailed(t *testing.T) {
	t.Run("path cannot be resolved", func(t *testing.T) {
		homedir.SetFailingForTest(t, errNoHomeDir)

		entries, err := defaultCommandHistoryFn()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "resolving command center history path")
		assert.Nil(t, entries)
	})

	t.Run("file cannot be read", func(t *testing.T) {
		home := t.TempDir()
		homedir.SetForTest(t, home)
		// The history file lives at ~/.config/panemux/<name>. Making that
		// directory a regular file leaves the path resolvable but the read
		// failing with ENOTDIR — the second arm, reached only because the
		// first one succeeded.
		require.NoError(t, os.MkdirAll(filepath.Join(home, ".config"), 0750))
		require.NoError(t, os.WriteFile(filepath.Join(home, ".config", "panemux"), []byte("x\n"), 0600))

		entries, err := defaultCommandHistoryFn()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "loading command center history")
		assert.NotContains(t, err.Error(), "resolving command center history path",
			"the path resolved fine; only the read failed")
		assert.Nil(t, entries)
	})
}
