package hostagent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReleasePlatformsFailBeforeDownloadUnlessSupported(t *testing.T) {
	for _, goos := range []string{"linux", "darwin", "windows"} {
		for _, arch := range []string{"amd64", "arm64", "386"} {
			t.Run(goos+"/"+arch, func(t *testing.T) {
				failure := errors.New("checksum download failed")
				calls := 0
				source := Source{Version: "1.2.3", Fetch: func(context.Context, string) ([]byte, error) {
					calls++
					return nil, failure
				}}
				_, err := source.Binary(context.Background(), goos, arch)
				if goos != "windows" && arch != "386" {
					require.ErrorIs(t, err, failure)
					require.Equal(t, 1, calls)
				} else {
					require.ErrorContains(t, err, "unsupported")
					require.Zero(t, calls)
				}
			})
		}
	}
}

func TestDownloadAcceptsExactlyTheSizeLimitWithoutTruncation(t *testing.T) {
	original := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = original })
	http.DefaultClient = &http.Client{Transport: releaseTransport(func(*http.Request) (*http.Response, error) {
		body := io.MultiReader(io.LimitReader(zeroBody{}, maxArchive-1), strings.NewReader("!"))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(body)}, nil
	})}
	data, err := fetchRelease(context.Background(), "https://example.invalid/agent.tar.gz")
	require.NoError(t, err)
	require.Len(t, data, maxArchive)
	require.Equal(t, byte('!'), data[len(data)-1])
}

func TestArchiveAcceptsExactlyTheBinarySizeLimitWithoutTruncation(t *testing.T) {
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	writer := tar.NewWriter(gz)
	require.NoError(t, writer.WriteHeader(&tar.Header{Name: binaryName, Size: maxArchive, Mode: 0700}))
	_, err := io.CopyN(writer, zeroBody{}, maxArchive-1)
	require.NoError(t, err)
	_, err = writer.Write([]byte("!"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	require.NoError(t, gz.Close())
	data, err := extractBinary(archive.Bytes())
	require.NoError(t, err)
	require.Len(t, data, maxArchive)
	require.Equal(t, byte('!'), data[len(data)-1])
}

func TestDevelopmentModuleReadErrorCannotBeIgnored(t *testing.T) {
	isolatedRuntime(t)
	failure := errors.New("module read failed")
	system.readFile = func(string) ([]byte, error) { return []byte("module panemux\n"), failure }
	_, err := (Source{Version: "dev", DevRoot: "/workspace/demo"}).Binary(context.Background(), "linux", "arm64")
	require.ErrorContains(t, err, "requires the panemux source directory")
}

func TestDevelopmentRootFailurePreservesItsCause(t *testing.T) {
	isolatedRuntime(t)
	failure := errors.New("cwd inaccessible")
	system.getwd = func() (string, error) { return "", failure }
	_, err := (Source{Version: "dev"}).Binary(context.Background(), "linux", "amd64")
	require.ErrorIs(t, err, failure)
	require.ErrorContains(t, err, "agent development root")
}
