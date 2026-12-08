package hostagent

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/cachedir"
)

func TestSocketPathFailsClosed(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	cachedir.SetFailingForTest(t, errors.New("no cache"))
	_, err := SocketPath()
	require.Error(t, err)
	cachedir.SetForTest(t, "relative")
	_, err = SocketPath()
	require.Error(t, err)
}

func TestSocketDirectoryAndSymlinks(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("XDG_RUNTIME_DIR", root)
	path, err := SocketPath()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "panemux", "agent.sock"), path)
	require.NoError(t, secureDirectory(filepath.Dir(path)))
	info, err := os.Lstat(filepath.Dir(path))
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0700), info.Mode().Perm())
	require.NoError(t, os.Symlink(root, filepath.Join(root, "link")))
	require.Error(t, secureDirectory(filepath.Join(root, "link", "child")))
	require.NoError(t, os.Chmod(filepath.Dir(path), 0755))
	require.Error(t, secureDirectory(filepath.Dir(path)))
}
