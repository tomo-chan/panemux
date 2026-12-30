package hostagent

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"panemux/internal/cachedir"
	"panemux/internal/homedir"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
)

func TestSharedBrowserCacheKeepsItsMode(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("XDG_RUNTIME_DIR", "")
	cachedir.SetForTest(t, root)
	shared := filepath.Join(root, "panemux")
	require.NoError(t, os.MkdirAll(filepath.Join(shared, "bin"), 0755))
	require.NoError(t, os.Chmod(shared, 0755))
	path, err := SocketPath()
	require.NoError(t, err)
	require.Equal(t, filepath.Join(shared, "agent", "agent.sock"), path)
	require.NoError(t, secureDirectory(filepath.Dir(path)))
	info, err := os.Stat(shared)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0755), info.Mode().Perm())
}

func TestConcurrentDaemonStartsBothSucceed(t *testing.T) {
	short, err := os.MkdirTemp("", "pa-*")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(short)) })
	root, err := filepath.EvalSymlinks(short)
	require.NoError(t, err)
	t.Setenv("XDG_RUNTIME_DIR", root)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	defer Stop(ctx)
	ready := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() { <-ready; _, err := Start(ctx); results <- err }()
	}
	close(ready)
	require.NoError(t, <-results)
	require.NoError(t, <-results)
}

func TestMissingAgentIsRememberedAcrossLanes(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return []byte("::panemux-agent\n{\"missing\":true}\n"), nil
	}), Source{})
	client := NewClient(tool, nil)
	defer client.Close()
	for _, full := range []bool{false, true} {
		_, _, err := client.Observe(context.Background(), "remote", full)
		require.Error(t, err)
	}
	require.Equal(t, 1, calls)
}

func TestFailedStopKeepsEnablementAndEnableDoesNotAcquire(t *testing.T) {
	failure := errors.New("stop failed")
	tool := NewTool(inputFunc(func(
		_ context.Context, _ host.Host, script string, _ io.Reader, _ ...string,
	) ([]byte, error) {
		if script == stopScript {
			return nil, failure
		}
		return []byte("::panemux-agent\n{\"version\":\"dev\",\"protocol\":3}\n"), nil
	}), Source{Fetch: func(context.Context, string) ([]byte, error) {
		t.Fatal("enable acquired a release")
		return nil, nil
	}})
	require.ErrorIs(t, tool.Stop(context.Background(), "remote"), failure)
	require.True(t, tool.enabled(stateKey("remote", "test-endpoint")))
	tool.mu.Lock()
	tool.stopped[stateKey("remote", "test-endpoint")] = true
	tool.mu.Unlock()
	state, err := tool.Enable(context.Background(), "remote")
	require.NoError(t, err)
	require.Equal(t, hosttools.Installed, state.Status)
	require.True(t, tool.enabled(stateKey("remote", "test-endpoint")))
}

func TestRecoveryReplacesUncooperativeBinaryAndRetiresFailedTransfer(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	pool := hostexec.New(hostexec.Options{})
	defer pool.Close()
	tool := NewTool(pool, scriptRelease(t, `#!/bin/sh
if [ "$1" = stop ]; then echo stuck >&2; exit 23; fi
echo '{"version":"1.2.3","protocol":3}'
`))
	_, err := tool.Install(context.Background(), host.Local)
	require.NoError(t, err)
	state, err := tool.Install(context.Background(), host.Local)
	require.NoError(t, err)
	require.Contains(t, state.Error, "23")
	require.NoError(t, tool.Remove(context.Background(), host.Local))
	require.Contains(t, tool.Check(context.Background(), host.Local).Error, "23")
	tool.source = scriptRelease(t, "#!/bin/sh\nexit 19\n")
	_, err = tool.Install(context.Background(), host.Local)
	require.ErrorContains(t, err, "19")
	files, err := filepath.Glob(filepath.Join(home, ".local/lib/panemux/.agent.*"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, path := range files {
		require.True(t, strings.HasSuffix(path, ".old"))
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Zero(t, info.Mode().Perm()&0111)
	}
}
