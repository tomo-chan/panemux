package hostagent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/homedir"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
)

func scriptRelease(t *testing.T, body string) Source {
	t.Helper()
	var archive bytes.Buffer
	gzipWriter := gzip.NewWriter(&archive)
	tarWriter := tar.NewWriter(gzipWriter)
	require.NoError(t, tarWriter.WriteHeader(&tar.Header{Name: "panemux-agent", Mode: 0700, Size: int64(len(body))}))
	_, err := tarWriter.Write([]byte(body))
	require.NoError(t, err)
	require.NoError(t, tarWriter.Close())
	require.NoError(t, gzipWriter.Close())
	checksum := sha256.Sum256(archive.Bytes())
	return Source{Version: "1.2.3", Fetch: func(_ context.Context, url string) ([]byte, error) {
		if strings.HasSuffix(url, "checksums.txt") {
			return fmt.Appendf(nil, "%x  panemux-agent_1.2.3_%s_%s.tar.gz\n", checksum, runtime.GOOS, runtime.GOARCH), nil
		}
		return archive.Bytes(), nil
	}}
}

func TestInstallUpdateStopRemoveUseInputBoundary(t *testing.T) {
	home := filepath.Join(t.TempDir(), "user ' ! home")
	require.NoError(t, os.Mkdir(home, 0700))
	homedir.SetForTest(t, home)
	pool := hostexec.New(hostexec.Options{})
	defer pool.Close()
	source := scriptRelease(t, fmt.Sprintf(`#!/bin/sh
case "$1" in
version) echo '{"version":"1.2.3","protocol":%d}';;
stop) printf stopped > "$HOME/agent-stopped";;
start) echo '{"socket":"/runtime/demo/agent.sock"}';;
*) exit 9;;
esac
`, Protocol))
	tool := NewTool(pool, source)
	ctx := context.Background()
	require.Equal(t, hosttools.Missing, tool.Check(ctx, host.Local).Status)
	state, err := tool.Install(ctx, host.Local)
	require.NoError(t, err)
	require.Equal(t, hosttools.Installed, state.Status)
	path, err := tool.start(ctx, host.Local)
	require.NoError(t, err)
	require.Equal(t, "/runtime/demo/agent.sock", path)
	require.NoError(t, tool.Stop(ctx, host.Local))
	_, err = tool.start(ctx, host.Local)
	require.Error(t, err)
	_, err = tool.Install(ctx, host.Local)
	require.NoError(t, err)
	require.NoError(t, tool.Remove(ctx, host.Local))
	require.Equal(t, hosttools.Missing, tool.Check(ctx, host.Local).Status)
	data, err := os.ReadFile(filepath.Join(home, "agent-stopped"))
	require.NoError(t, err)
	require.Equal(t, "stopped", string(data))
	_, err = os.Stat(filepath.Join(home, ".local/lib/panemux/panemux-agent.old"))
	require.NoError(t, err)
}

func TestAgentInstallerRejectsSymlinkAndMissingHome(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	require.NoError(t, os.Mkdir(home, 0700))
	homedir.SetForTest(t, home)
	require.NoError(t, os.Symlink(root, filepath.Join(home, ".local")))
	pool := hostexec.New(hostexec.Options{})
	defer pool.Close()
	tool := NewTool(pool, scriptRelease(t, "#!/bin/sh\nexit 0\n"))
	_, err := tool.Install(context.Background(), host.Local)
	require.ErrorContains(t, err, "symlink")
	homedir.SetFailingForTest(t, errors.New("home missing"))
	_, err = tool.Install(context.Background(), host.Local)
	require.ErrorContains(t, err, "home missing")
}
