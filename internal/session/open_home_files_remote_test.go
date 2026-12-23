package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func holdSyntheticAgyPresenceLock(t *testing.T, home string) string {
	t.Helper()
	stateDir := filepath.Join(home, ".gemini", "antigravity-cli", "presence")
	require.NoError(t, os.MkdirAll(stateDir, 0o700))
	name := "55555555-5555-4555-8555-555555555555.lock"
	path := filepath.Join(stateDir, name)
	require.NoError(t, os.WriteFile(path, []byte("synthetic"), 0o600))
	file, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	return "presence/" + name
}

func runOpenHomeProbeAsShell(home string, rcBanner bool) func(string) ([]byte, error) {
	return func(probe string) ([]byte, error) {
		if rcBanner {
			probe = "printf 'rc banner\\n'; " + probe
		}
		command := exec.Command("/bin/sh", "-c", probe) //nolint:gosec // the test runs the fixed generated probe under test
		command.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		return command.Output()
	}
}

func requireOpenHomeProbeShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS != goosLinux && runtime.GOOS != goosDarwin {
		t.Skip("the local shell probe stands in for linux and darwin SSH hosts")
	}
}

func TestRemoteWorkdirHostOpenHomeFilesUsesTheResolvedHome(t *testing.T) {
	requireOpenHomeProbeShell(t)
	realHome, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	linkHome := filepath.Join(t.TempDir(), "home-link")
	require.NoError(t, os.Symlink(realHome, linkHome))
	want := holdSyntheticAgyPresenceLock(t, realHome)
	host := remoteWorkdirHost{logScope: "test", run: runOpenHomeProbeAsShell(linkHome, false)}

	got, err := host.OpenHomeFiles(os.Getpid(), ".gemini/antigravity-cli")

	require.NoError(t, err)
	assert.Contains(t, got, want)
}
