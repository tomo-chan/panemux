package session

import (
	"os"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseFramedOpenFileEvidenceRequiresAFieldTagAndNonEmptyValue(t *testing.T) {
	home, paths := parseFramedOpenFileEvidence([]byte(
		"h/home/user\x00n/home/user/state/file\x00n\x00xignored\x00a\x00\nn/home/user/state/next\x00n/\x00",
	))

	assert.Equal(t, "/home/user", home)
	assert.Equal(t, []string{"/home/user/state/file", "/home/user/state/next", "/"}, paths)
}

func TestValidateOpenHomeRootRejectsEitherUnsafeShape(t *testing.T) {
	assert.NoError(t, validateOpenHomeRoot(".gemini/antigravity-cli"))
	assert.Error(t, validateOpenHomeRoot("bad root"))
	assert.Error(t, validateOpenHomeRoot("foo..bar"))
	assert.Error(t, validateOpenHomeRoot("../outside"))
}

func TestOpenHomeRelativePathsRequiresAHomeAndANonEmptyRelativePath(t *testing.T) {
	assert.Empty(t, openHomeRelativePaths("", ".gemini/antigravity-cli", []string{
		"/ignored/presence/file.lock",
	}))

	got := openHomeRelativePaths("/home/demo/", ".gemini/antigravity-cli", []string{
		"/home/demo/.gemini/antigravity-cli",
		"/home/demo/.gemini/antigravity-cli/presence/file.lock",
		"/home/demo/.gemini/antigravity-cli/presence/bad\tname.lock",
	})

	assert.Equal(t, []string{"presence/file.lock"}, got)
}

func TestOpenHomeFilePathsForPIDReadsTheCurrentProcess(t *testing.T) {
	if runtime.GOOS != goosLinux && runtime.GOOS != goosDarwin {
		t.Skip("open-file inspection is implemented for linux and darwin")
	}

	paths, err := openHomeFilePathsForPID(os.Getpid())

	require.NoError(t, err)
	assert.NotEmpty(t, paths)
}
