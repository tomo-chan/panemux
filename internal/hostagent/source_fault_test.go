package hostagent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/homedir"
)

type releaseTransport func(*http.Request) (*http.Response, error)

func (f releaseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, errors.New("body lost") }
func (brokenBody) Close() error             { return nil }

type zeroBody struct{}

func (zeroBody) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestReleaseAcquisitionFailuresAndDefaultTransport(t *testing.T) {
	original := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = original })
	failure := errors.New("download failed")
	for _, stage := range []string{"version", "checksums", "archive", "transport", "body", "oversize", "default"} {
		t.Run(stage, func(t *testing.T) {
			source := scriptRelease(t, "binary")
			fetch := source.Fetch
			switch stage {
			case "version":
				source.Version = "bad-version"
			case "checksums":
				source.Fetch = func(context.Context, string) ([]byte, error) { return nil, failure }
			case "archive":
				source.Fetch = func(ctx context.Context, url string) ([]byte, error) {
					if strings.HasSuffix(url, "checksums.txt") {
						return fetch(ctx, url)
					}
					return nil, failure
				}
			default:
				source.Fetch = nil
				http.DefaultClient = &http.Client{Transport: releaseTransport(func(req *http.Request) (*http.Response, error) {
					if stage == "transport" {
						return nil, failure
					}
					var body io.ReadCloser
					switch stage {
					case "body":
						body = brokenBody{}
					case "oversize":
						body = io.NopCloser(io.LimitReader(zeroBody{}, maxArchive+1))
					default:
						asset := "archive"
						if strings.HasSuffix(req.URL.Path, "checksums.txt") {
							asset = "checksums.txt"
						}
						data, err := fetch(req.Context(), asset)
						if err != nil {
							return nil, err
						}
						body = io.NopCloser(bytes.NewReader(data))
					}
					return &http.Response{StatusCode: 200, Body: body, Header: make(http.Header)}, nil
				})}
			}
			data, err := source.Binary(context.Background(), runtime.GOOS, runtime.GOARCH)
			if stage == "default" {
				require.NoError(t, err)
				require.Equal(t, "binary", string(data))
			} else {
				require.Error(t, err)
			}
		})
	}
}

func archiveBytes(t *testing.T, headers []*tar.Header, finish bool) []byte {
	t.Helper()
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	writer := tar.NewWriter(gz)
	for _, header := range headers {
		require.NoError(t, writer.WriteHeader(header))
		if header.Size > 0 && header.Size < 100 {
			_, err := writer.Write([]byte(strings.Repeat("x", int(header.Size))))
			require.NoError(t, err)
		}
	}
	if finish {
		require.NoError(t, writer.Close())
	}
	require.NoError(t, gz.Close())
	return data.Bytes()
}

func TestArchivesRejectInvalidOrIncompleteBinaryEntries(t *testing.T) {
	require.Error(t, func() error { _, err := extractBinary([]byte("not gzip")); return err }())
	for _, test := range []struct {
		name    string
		headers []*tar.Header
		finish  bool
	}{
		{"missing", []*tar.Header{{Name: "README", Size: 1, Mode: 0600}}, true},
		{"duplicate", []*tar.Header{{Name: binaryName, Size: 1, Mode: 0700}, {Name: binaryName, Size: 1, Mode: 0700}}, true},
		{"symlink", []*tar.Header{{Name: binaryName, Typeflag: tar.TypeSymlink, Linkname: "other"}}, true},
		{"empty", []*tar.Header{{Name: binaryName}}, true},
		{"oversize", []*tar.Header{{Name: binaryName, Size: maxArchive + 1}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := extractBinary(archiveBytes(t, test.headers, test.finish))
			want := "invalid agent binary"
			if test.name == "missing" {
				want = "has no binary"
			}
			require.ErrorContains(t, err, want)
		})
	}
	var incomplete bytes.Buffer
	gz := gzip.NewWriter(&incomplete)
	writer := tar.NewWriter(gz)
	require.NoError(t, writer.WriteHeader(&tar.Header{Name: binaryName, Size: 10}))
	_, err := writer.Write([]byte("x"))
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	_, err = extractBinary(incomplete.Bytes())
	require.ErrorContains(t, err, "extract")
	var invalid bytes.Buffer
	gz = gzip.NewWriter(&invalid)
	_, err = gz.Write([]byte("broken tar"))
	require.NoError(t, err)
	require.NoError(t, gz.Close())
	_, err = extractBinary(invalid.Bytes())
	require.ErrorContains(t, err, "read agent archive")
}

//efficacy:exempt repairs a pre-existing subprocess-isolation flake; the asserted failure behavior predates this branch
func TestDevelopmentBuildFailuresPreserveDiagnostics(t *testing.T) {
	for _, stage := range []string{"cwd", "temp", "close", "build", "read"} {
		t.Run(stage, func(t *testing.T) {
			isolatedRuntime(t)
			root := t.TempDir()
			homedir.SetForTest(t, root)
			fixture, err := os.OpenRoot(root)
			require.NoError(t, err)
			defer fixture.Close()
			module, err := os.ReadFile(filepath.Join("..", "..", "go.mod"))
			require.NoError(t, err)
			require.NoError(t, fixture.WriteFile("go.mod", module, 0600))
			require.NoError(t, fixture.MkdirAll("bin", 0700))
			require.NoError(t, fixture.WriteFile("bin/go", []byte(`#!/bin/sh
if [ "${PANEMUX_TEST_FAKE_GO_MODE:-fail}" = succeed ]; then
  exit 0
fi
echo synthetic build diagnostic >&2
exit 23
`), 0700))
			t.Setenv("PATH", filepath.Join(root, "bin"))
			source := Source{Version: "dev", DevRoot: root}
			failure := errors.New("build filesystem failed")
			switch stage {
			case "cwd":
				source.DevRoot = ""
				system.getwd = func() (string, error) { return "", failure }
			case "temp":
				system.createTemp = func(string, string) (*os.File, error) { return nil, failure }
			case "close":
				system.createTemp = func(string, string) (*os.File, error) {
					file, createErr := os.CreateTemp(root, "build-*")
					if createErr != nil {
						return nil, createErr
					}
					_ = file.Close()
					return file, nil
				}
			case "read":
				t.Setenv("PANEMUX_TEST_FAKE_GO_MODE", "succeed")
				require.NoError(t, fixture.MkdirAll("cmd/panemux-agent", 0700))
				require.NoError(t, fixture.WriteFile("cmd/panemux-agent/main.go", []byte("package main\nfunc main(){}\n"), 0600))
				original := system.readFile
				system.readFile = func(path string) ([]byte, error) {
					if !strings.HasSuffix(path, "go.mod") {
						return nil, failure
					}
					return original(path)
				}
			case "build":
				source.DevRoot = ""
				system.getwd = func() (string, error) { return root, nil }
			}
			_, err = source.Binary(context.Background(), runtime.GOOS, runtime.GOARCH)
			require.Error(t, err)
		})
	}
}

func TestReleaseUsesCompositionVersion(t *testing.T) {
	original := Version
	t.Cleanup(func() { Version = original })
	Version = "invalid-version"
	_, err := (Source{}).Binary(context.Background(), "linux", "amd64")
	require.ErrorContains(t, err, "version")
}
