package hostagent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"

	"panemux/internal/hostexec"
)

// Version is set by the panemux composition root, matching its release tag.
var Version = developmentVersion

type Source struct {
	Fetch   func(context.Context, string) ([]byte, error)
	Version string
	DevRoot string
}

const maxArchive = 128 << 20
const archARM64 = "arm64"
const archAMD64 = "amd64"
const goosDarwin = "darwin"
const goosLinux = "linux"
const developmentVersion = "dev"
const binaryName = "panemux-agent"

var releaseVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$`)

func (s Source) Binary(ctx context.Context, goos, arch string) ([]byte, error) {
	if (goos != goosLinux && goos != goosDarwin) || (arch != archAMD64 && arch != archARM64) {
		return nil, errors.New("unsupported agent platform")
	}
	if s.Version == "" {
		s.Version = Version
	}
	if s.Version == developmentVersion {
		return s.build(ctx, goos, arch)
	}
	if !releaseVersion.MatchString(s.Version) {
		return nil, errors.New("invalid agent release version")
	}
	if s.Fetch == nil {
		s.Fetch = fetchRelease
	}
	name := "panemux-agent_" + s.Version + "_" + goos + "_" + arch + ".tar.gz"
	base := "https://github.com/tomo-chan/panemux/releases/download/v" + s.Version + "/"
	checksums, err := s.Fetch(ctx, base+"checksums.txt")
	if err != nil {
		return nil, fmt.Errorf("agent checksums: %w", err)
	}
	archive, err := s.Fetch(ctx, base+name)
	if err != nil {
		return nil, fmt.Errorf("agent archive: %w", err)
	}
	sum := sha256.Sum256(archive)
	matches := 0
	for line := range strings.Lines(string(checksums)) {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == name && fields[0] == hex.EncodeToString(sum[:]) {
			matches++
		}
	}
	if matches != 1 {
		return nil, errors.New("agent archive checksum mismatch or missing checksum")
	}
	return extractBinary(archive)
}

func fetchRelease(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("agent download request: %w", err)
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("agent download: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("agent download HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxArchive+1))
	if err != nil {
		return nil, fmt.Errorf("read agent download: %w", err)
	}
	if len(data) > maxArchive {
		return nil, errors.New("agent download exceeds size limit")
	}
	return data, nil
}

func extractBinary(archive []byte) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("open agent archive: %w", err)
	}
	defer gz.Close()
	reader := tar.NewReader(gz)
	var binary []byte
	for {
		header, nextErr := reader.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return nil, fmt.Errorf("read agent archive: %w", nextErr)
		}
		if header.Name != binaryName {
			continue
		}
		if binary != nil || header.Typeflag != tar.TypeReg || header.Size <= 0 || header.Size > maxArchive {
			return nil, errors.New("invalid agent binary archive entry")
		}
		binary, err = io.ReadAll(io.LimitReader(reader, maxArchive+1))
		if err != nil {
			return nil, fmt.Errorf("extract agent binary: %w", err)
		}
	}
	if len(binary) == 0 {
		return nil, errors.New("agent archive has no binary")
	}
	return binary, nil
}

const buildScript = `set -eu
cd "$1"
export GOOS="$2" GOARCH="$3" CGO_ENABLED=0
exec go build -o "$4" ./cmd/panemux-agent
`

func (s Source) build(ctx context.Context, goos, arch string) ([]byte, error) {
	root := s.DevRoot
	if root == "" {
		var err error
		root, err = system.getwd()
		if err != nil {
			return nil, fmt.Errorf("agent development root: %w", err)
		}
	}
	module, err := system.readFile(filepath.Join(root, "go.mod"))
	if err != nil || !strings.HasPrefix(string(module), "module panemux\n") {
		return nil, errors.New("development agent installation requires the panemux source directory")
	}
	file, err := system.createTemp("", "panemux-agent-build-*")
	if err != nil {
		return nil, fmt.Errorf("agent build output: %w", err)
	}
	path := file.Name()
	if err = file.Close(); err != nil {
		return nil, fmt.Errorf("close build output: %w", err)
	}
	defer func() { _ = system.remove(path) }()
	_, diagnostics, err := hostexec.RunLocalSplit(ctx, buildScript, nil, root, goos, arch, path)
	if err != nil {
		return nil, fmt.Errorf("build agent: %w: %s", err, diagnostics)
	}
	data, err := system.readFile(path)
	if err != nil {
		return nil, fmt.Errorf("read agent build: %w", err)
	}
	return data, nil
}
