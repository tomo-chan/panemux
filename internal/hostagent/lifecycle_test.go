package hostagent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"panemux/internal/cachedir"
)

// The detached child is the test executable, serving synthetic state only.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "__serve" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		service := newObservationTestService(func(context.Context, string) ([]byte, error) {
			return nil, context.Canceled
		}, nil)
		defer service.Close()
		if err := ServeLocal(ctx, NewServer(ServerOptions{Collect: observeLocal(service)})); err != nil {
			fmt.Fprintln(os.Stderr, err)
			if errors.Is(err, ErrAlreadyRunning) {
				os.Exit(AlreadyRunningExitCode)
			}
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func TestStopRetiresOnlyAValidatedStaleSocket(t *testing.T) {
	short, err := os.MkdirTemp("", "pa-*")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(short)) })
	root, err := filepath.EvalSymlinks(short)
	require.NoError(t, err)
	t.Setenv("XDG_RUNTIME_DIR", root)
	path, err := SocketPath()
	require.NoError(t, err)
	require.NoError(t, secureDirectory(filepath.Dir(path)))
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	require.NoError(t, err)
	listener.SetUnlinkOnClose(false)
	require.NoError(t, os.Chmod(path, 0600))
	require.NoError(t, listener.Close())
	require.NoError(t, Stop(context.Background()))
	_, err = os.Lstat(path)
	require.True(t, os.IsNotExist(err))
}

func TestDaemonStartReuseAndStop(t *testing.T) {
	short, err := os.MkdirTemp("", "pa-*")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(short)) })
	root, err := filepath.EvalSymlinks(short)
	require.NoError(t, err)
	t.Setenv("XDG_RUNTIME_DIR", root)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	path, err := Start(ctx)
	require.NoError(t, err)
	defer Stop(ctx)
	again, err := Start(ctx)
	require.NoError(t, err)
	require.Equal(t, path, again)
	info, err := os.Lstat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	require.NoError(t, Stop(ctx))
	require.NoError(t, Stop(ctx))
	_, err = os.Lstat(path)
	require.True(t, os.IsNotExist(err))
}

func TestPrivateFilesAndCachePath(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("XDG_RUNTIME_DIR", "")
	cachedir.SetForTest(t, root)
	path, err := SocketPath()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "panemux", "agent", "agent.sock"), path)
	require.NoError(t, secureDirectory(filepath.Dir(path)))
	require.NoError(t, os.Symlink(filepath.Join(root, "target"), path+".log"))
	_, err = privateFile(path + ".log")
	require.Error(t, err)
	require.NoError(t, os.WriteFile(path, []byte("not a socket"), 0600))
	require.Error(t, validateSocket(path))
	file, err := privateFile(path + ".lock")
	require.NoError(t, err)
	require.NoError(t, file.Close())
}

func TestSingleUseStopDialerRejectsReuse(t *testing.T) {
	conn, peer := net.Pipe()
	defer conn.Close()
	defer peer.Close()
	dialer := singleUseStopDialer(conn)
	first, err := dialer(context.Background(), "hostagent-stop")
	require.NoError(t, err)
	require.Equal(t, conn, first)
	_, err = dialer(context.Background(), "hostagent-stop")
	require.ErrorContains(t, err, "reused")
}
