package hostagent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReleaseSourceChecksArchiveBeforeExtracting(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: "panemux-agent", Mode: 0755, Size: 3}))
	_, err := tw.Write([]byte("bin"))
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	name := "panemux-agent_1.2.3_linux_arm64.tar.gz"
	sum := sha256.Sum256(buf.Bytes())
	source := Source{Version: "1.2.3", Fetch: func(_ context.Context, url string) ([]byte, error) {
		if url == "https://github.com/tomo-chan/panemux/releases/download/v1.2.3/checksums.txt" {
			return fmt.Appendf(nil, "%x  %s\n", sum, name), nil
		}
		return buf.Bytes(), nil
	}}
	data, err := source.Binary(context.Background(), "linux", "arm64")
	require.NoError(t, err)
	require.Equal(t, []byte("bin"), data)
	source.Fetch = func(context.Context, string) ([]byte, error) { return []byte("invalid"), nil }
	_, err = source.Binary(context.Background(), "linux", "arm64")
	require.ErrorContains(t, err, "checksum")
	_, err = source.Binary(context.Background(), "windows", "arm64")
	require.Error(t, err)
}

func TestReleaseDownloadAndLocalCrossBuild(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			w.WriteHeader(503)
			return
		}
		_, _ = w.Write([]byte("archive"))
	}))
	defer server.Close()
	data, err := fetchRelease(context.Background(), server.URL)
	require.NoError(t, err)
	require.Equal(t, "archive", string(data))
	_, err = fetchRelease(context.Background(), server.URL+"/missing")
	require.ErrorContains(t, err, "503")
	_, err = fetchRelease(context.Background(), "://")
	require.Error(t, err)
	root := t.TempDir()
	fixture, err := os.OpenRoot(root)
	require.NoError(t, err)
	defer fixture.Close()
	require.NoError(t, fixture.MkdirAll("cmd/panemux-agent", 0700))
	module, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
	require.NoError(t, err)
	require.NoError(t, fixture.WriteFile("go.mod", module, 0600))
	require.NoError(t, fixture.WriteFile("cmd/panemux-agent/main.go",
		[]byte("package main\nfunc main(){}\n"), 0600))
	source := Source{Version: "dev", DevRoot: root}
	data, err = source.Binary(context.Background(), "linux", archARM64)
	require.NoError(t, err)
	require.Equal(t, []byte{0x7f, 'E', 'L', 'F'}, data[:4])
	source.DevRoot = t.TempDir()
	_, err = source.Binary(context.Background(), "linux", archARM64)
	require.Error(t, err)
}
