package hostagent

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func isolatedRuntime(t *testing.T) string {
	t.Helper()
	original := system
	t.Cleanup(func() { system = original })
	short, err := os.MkdirTemp("", "pa-*")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(short)) })
	root, err := filepath.EvalSymlinks(short)
	require.NoError(t, err)
	t.Setenv("XDG_RUNTIME_DIR", root)
	path, err := SocketPath()
	require.NoError(t, err)
	return path
}

func TestSocketFilesystemFailuresFailClosed(t *testing.T) {
	failure := errors.New("filesystem unavailable")
	for _, stage := range []string{"ancestry", "base-mode", "mkdir", "final-stat", "socket-stat", "bind", "chmod"} {
		t.Run(stage, func(t *testing.T) {
			path := isolatedRuntime(t)
			switch stage {
			case "ancestry":
				system.lstat = func(string) (os.FileInfo, error) { return nil, failure }
			case "base-mode":
				require.NoError(t, os.Chmod(filepath.Dir(filepath.Dir(path)), 0777))
			case "mkdir":
				system.mkdirAll = func(string, os.FileMode) error { return failure }
			case "final-stat":
				calls := 0
				original := system.lstat
				system.lstat = func(p string) (os.FileInfo, error) {
					if p == filepath.Dir(path) {
						calls++
						if calls == 2 {
							return nil, failure
						}
					}
					return original(p)
				}
			case "socket-stat":
				require.NoError(t, secureDirectory(filepath.Dir(path)))
				require.Error(t, validateSocket(path))
				return
			case "bind":
				path = filepath.Join(filepath.Dir(path), strings.Repeat("s", 200))
			case "chmod":
				system.chmod = func(string, os.FileMode) error { return failure }
			}
			listener, err := listen(path)
			require.Error(t, err)
			require.Nil(t, listener)
		})
	}
	require.Error(t, secureDirectory("relative"))
	require.Error(t, validateSocket("relative/socket"))
}

func TestDaemonFilesystemAndLaunchFailures(t *testing.T) {
	for _, stage := range []string{"directory", "lock", "existing-file", "stat", "remove", "listen",
		"executable", "log", "truncate", "exec", "exit", "cancel", "private-mode"} {
		t.Run(stage, func(t *testing.T) { daemonFailure(t, stage) })
	}
}

func daemonFailure(t *testing.T, stage string) {
	t.Helper()
	failure := errors.New("disk failed")
	path := isolatedRuntime(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	switch stage {
	case "directory":
		system.mkdirAll = func(string, os.FileMode) error { return failure }
	case "lock":
		system.openFile = func(string, int, os.FileMode) (*os.File, error) { return nil, failure }
	case "existing-file":
		require.NoError(t, secureDirectory(filepath.Dir(path)))
		require.NoError(t, os.WriteFile(path, nil, 0600))
	case "stat":
		original := system.lstat
		system.lstat = func(p string) (os.FileInfo, error) {
			if p == path {
				return nil, failure
			}
			return original(p)
		}
	case "remove":
		staleSocket(t, path)
		system.remove = func(string) error { return failure }
	case "listen":
		system.listen = func(string, *net.UnixAddr) (*net.UnixListener, error) { return nil, failure }
	default:
		configureLaunchFailure(t, stage, path, cancel)
		_, err := Start(ctx)
		require.Error(t, err)
		return
	}
	require.Error(t, ServeLocal(ctx, NewServer(ServerOptions{})))
}

func configureLaunchFailure(t *testing.T, stage, path string, cancel context.CancelFunc) {
	t.Helper()
	failure := errors.New("disk failed")
	switch stage {
	case "executable":
		system.executable = func() (string, error) { return "", failure }
	case "log":
		require.NoError(t, secureDirectory(filepath.Dir(path)))
		require.NoError(t, os.Symlink("missing", path+".log"))
	case "truncate":
		require.NoError(t, secureDirectory(filepath.Dir(path)))
		require.NoError(t, os.WriteFile(path+".log", nil, 0600))
		original := system.openFile
		system.openFile = func(p string, f int, m os.FileMode) (*os.File, error) {
			if strings.HasSuffix(p, ".log") {
				return os.Open(p)
			}
			return original(p, f, m)
		}
	case "exec":
		system.executable = func() (string, error) { return "/nonexistent/agent", nil }
	case "exit":
		system.executable = func() (string, error) { return "/usr/bin/false", nil }
	case "cancel":
		cancel()
		system.executable = func() (string, error) { return "/usr/bin/true", nil }
	case "private-mode":
		require.NoError(t, secureDirectory(filepath.Dir(path)))
		require.NoError(t, os.WriteFile(path+".log", nil, 0600))
		require.NoError(t, os.Chmod(path+".log", 0644))
	}
}

func staleSocket(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, secureDirectory(filepath.Dir(path)))
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	require.NoError(t, err)
	listener.SetUnlinkOnClose(false)
	require.NoError(t, os.Chmod(path, 0600))
	require.NoError(t, listener.Close())
}

func TestStaleSocketRetirementNeverStealsALiveLock(t *testing.T) {
	failure := errors.New("socket unavailable")
	for _, stage := range []string{"lock-file", "held-lock", "revalidation", "unlink"} {
		t.Run(stage, func(t *testing.T) {
			path := isolatedRuntime(t)
			staleSocket(t, path)
			switch stage {
			case "lock-file":
				system.openFile = func(string, int, os.FileMode) (*os.File, error) { return nil, failure }
			case "held-lock":
				system.flock = func(int, int) error { return syscall.EWOULDBLOCK }
			case "revalidation":
				original := system.lstat
				calls := 0
				system.lstat = func(p string) (os.FileInfo, error) {
					if p == path {
						calls++
						if calls == 2 {
							return nil, failure
						}
					}
					return original(p)
				}
			case "unlink":
				system.remove = func(string) error { return failure }
			}
			require.Error(t, retireStoppedSocket(path, failure))
			_, err := os.Lstat(path)
			require.NoError(t, err, "failure must leave the socket untouched")
		})
	}
}
