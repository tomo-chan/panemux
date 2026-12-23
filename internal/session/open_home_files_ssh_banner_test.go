package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemoteWorkdirHostOpenHomeFilesIgnoresRCOutputBeforeTheStartMarker(t *testing.T) {
	requireOpenHomeProbeShell(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	want := holdSyntheticAgyPresenceLock(t, home)
	host := remoteWorkdirHost{logScope: "test", run: runOpenHomeProbeAsShell(home, true)}

	got, err := host.OpenHomeFiles(os.Getpid(), ".gemini/antigravity-cli")

	require.NoError(t, err)
	assert.Contains(t, got, want)
}
