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

func TestParseFramedOpenFileEvidenceDecodesLsofEscapes(t *testing.T) {
	var evidence []byte
	for _, path := range []string{
		"/plain",
		"/back\\\\slash",
		"/c\\b\\f\\r\\n\\t",
		"/caret^A^@^_",
		"/hex\\xc3\\xa9\\x4a",
		"/literal\\\\x41",
	} {
		evidence = appendOpenFileField(evidence, 'n', path)
	}

	_, paths := parseFramedOpenFileEvidence(evidence)

	assert.Equal(t, []string{
		"/plain",
		"/back\\slash",
		"/c\b\f\r\n\t",
		"/caret\x01\x00\x1f",
		"/hex\xc3\xa9J",
		"/literal\\x41",
	}, paths)
}

func TestParseFramedOpenFileEvidenceKeepsProcNamesRaw(t *testing.T) {
	var evidence []byte
	evidence = appendOpenFileField(evidence, 'N', "/proc\\x41-name")

	_, paths := parseFramedOpenFileEvidence(evidence)

	assert.Equal(t, []string{"/proc\\x41-name"}, paths)
}

func TestParseFramedOpenFileEvidenceDropsUnusableLsofEscapes(t *testing.T) {
	var evidence []byte
	for _, path := range []string{
		"/valid",
		"/unknown\\qescape",
		"/trailing\\",
		"/short\\x4hex",
		"/bad\\xzzhex",
	} {
		evidence = appendOpenFileField(evidence, 'n', path)
	}

	_, paths := parseFramedOpenFileEvidence(evidence)

	assert.Equal(t, []string{"/valid"}, paths)
}

func TestOpenHomeEvidenceDecodesLsofEscapesBeforeAnchoring(t *testing.T) {
	home := "/home/demo\\back-é"
	var evidence []byte
	evidence = appendOpenFileField(evidence, 'h', home)
	evidence = appendOpenFileField(evidence, 'n',
		"/home/demo\\\\back-\\xc3\\xa9/.gemini/antigravity-cli/presence/11111111-1111-4111-8111-111111111111.lock")
	evidence = appendOpenFileField(evidence, 'n',
		"/home/demo\\\\back-\\xc3\\xa9/.gemini/antigravity-cli/presence/bad\\tname.lock")

	_, paths := parseFramedOpenFileEvidence(evidence)
	got := openHomeRelativePaths(home, ".gemini/antigravity-cli", paths)

	assert.Equal(t, []string{"presence/11111111-1111-4111-8111-111111111111.lock"}, got)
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
