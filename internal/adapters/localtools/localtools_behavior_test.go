package localtools

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

// emptyPATH points PATH at a directory containing nothing, so every
// exec.LookPath for a BARE name in the test's scope fails.
//
// It does not neutralize a lookup of an absolute path: exec.LookPath checks a
// name containing a slash directly and never consults PATH. FindVSCode's darwin
// fallback is exactly that shape, which is what requireNoVSCodeAppBundle below
// exists for.
func emptyPATH(t *testing.T) {
	t.Helper()

	t.Setenv("PATH", t.TempDir())
}

// vscodeAppBundleBin mirrors the darwin fallback path FindVSCode probes. It is
// duplicated here rather than exported, because what the tests below need is
// not the value the adapter uses but the answer to "can this machine make
// FindVSCode fail at all".
const vscodeAppBundleBin = "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"

// requireNoVSCodeAppBundle skips a test that needs FindVSCode to report "not
// found" when this machine has VSCode installed where the darwin fallback looks.
//
// emptyPATH cannot hide that copy (see above), so on such a machine FindVSCode
// succeeds and the test would be a false failure. CI is linux, where the branch
// is not reachable at all, so this only ever fires on a developer's Mac.
func requireNoVSCodeAppBundle(t *testing.T) {
	t.Helper()

	if runtime.GOOS != "darwin" {
		return
	}
	if _, err := exec.LookPath(vscodeAppBundleBin); err == nil {
		t.Skip("VSCode is installed at " + vscodeAppBundleBin + ", so FindVSCode cannot be made to fail here")
	}
}

// writeFakeBinary writes an executable script named name and returns its path.
func writeFakeBinary(t *testing.T, dir, name, body string) string {
	t.Helper()

	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	require.NoError(t, os.Chmod(path, 0o755))
	return path
}

// stubGitOnPath puts a `git` on PATH that runs body and nothing else, so a
// test can choose both what the probe prints and how it exits. Scoped to the
// calling test by t.Setenv, so the tests around it still use the real git.
func stubGitOnPath(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "git")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o600))
	// Written 0600 and made executable afterwards rather than written 0700:
	// gosec's G306 caps WriteFile at 0600, and a chmod is clearer here than a
	// suppression.
	require.NoError(t, os.Chmod(path, 0o700))
	t.Setenv("PATH", dir)
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()

	cmd := exec.Command("git", args...) //nolint:gosec // G204: trusted test args
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s failed: %s", strings.Join(args, " "), string(out))
}

func TestReadDirReturnsLocalDirectoryEntries(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "child"), 0o755))

	entries, err := New().ReadDir(dir)

	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "child", entries[0].Name())
	assert.True(t, entries[0].IsDir())
}

func TestGitAvailable_ReportsAMissingGitBinary(t *testing.T) {
	emptyPATH(t)

	err := New().GitAvailable()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "finding git binary")
}

func TestGitAvailableResolvesGitFromPATH(t *testing.T) {
	dir := t.TempDir()
	writeFakeBinary(t, dir, "git", "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", dir)

	require.NoError(t, New().GitAvailable())
}

func TestInspectGitContext_RelativeCWD_ReportsInvalidCWD(t *testing.T) {
	ctx, err := New().InspectGitContext("relative/path")

	require.Error(t, err)
	assert.Equal(t, ports.GitContext{}, ctx)

	var ctxErr *ports.GitContextError
	require.ErrorAs(t, err, &ctxErr)
	assert.Equal(t, "local", ctxErr.Transport)
	assert.Equal(t, "validate local working directory", ctxErr.Operation)
	assert.Equal(t, "relative/path", ctxErr.CWD)
	assert.Equal(t, ports.GitContextCauseInvalidCWD, ctxErr.Cause)
}

// The toplevel lookup succeeding is no proof the worktree stays readable:
// the common-dir query is a second round trip and its failure must surface as
// the lookup's own error rather than a silently empty CommonDir. The stub git
// answers the first query and fails every other, so the test cannot pass by
// git being broken outright.
func TestInspectGitContext_CommonDirFailure_ReturnsTheLookupError(t *testing.T) {
	stubGitOnPath(t, `if [ "$*" = "rev-parse --show-toplevel" ]; then
	printf '/tmp/stubbed-repo\n'
	exit 0
fi
echo 'fatal: bad object HEAD' >&2
exit 1
`)

	ctx, err := New().InspectGitContext(t.TempDir())

	require.Error(t, err)
	assert.Equal(t, ports.GitContext{}, ctx)
	var ctxErr *ports.GitContextError
	require.ErrorAs(t, err, &ctxErr)
	assert.Equal(t, "git rev-parse --path-format=absolute --git-common-dir", ctxErr.Operation)
	assert.Equal(t, ports.GitContextCauseGitMetadata, ctxErr.Cause)
	assert.Equal(t, "fatal: bad object HEAD", ctxErr.Stderr)
}

func TestInspectGitContext_GitNotInstalled_IsNamedAsTheCause(t *testing.T) {
	dir := t.TempDir()
	emptyPATH(t)

	_, err := New().InspectGitContext(dir)

	require.Error(t, err)
	var ctxErr *ports.GitContextError
	require.ErrorAs(t, err, &ctxErr)
	assert.Equal(t, ports.GitContextCauseGitNotInstalled, ctxErr.Cause)
	assert.Equal(t, "git is not installed or not available in PATH", ctxErr.CauseMessage)
}

func TestFindGHResolutionOrder(t *testing.T) {
	t.Run("configured path wins", func(t *testing.T) {
		path, err := New().findGH("/opt/gh/bin/gh")

		require.NoError(t, err)
		assert.Equal(t, "/opt/gh/bin/gh", path)
	})

	t.Run("falls back to PATH", func(t *testing.T) {
		dir := t.TempDir()
		want := writeFakeBinary(t, dir, "gh", "#!/bin/sh\nexit 0\n")
		t.Setenv("PATH", dir)

		path, err := New().findGH("")

		require.NoError(t, err)
		assert.Equal(t, want, path)
	})

	t.Run("reports not found", func(t *testing.T) {
		emptyPATH(t)

		path, err := New().findGH("")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "finding gh binary")
		assert.Empty(t, path)
	})
}

func TestFindVSCodeForPlatformUsesTheDarwinAppFallback(t *testing.T) {
	calls := []string{}
	lookPath := func(name string) (string, error) {
		calls = append(calls, name)
		if name == vscodeAppBundleBin {
			return name, nil
		}
		return "", errors.New("not found")
	}

	path, err := findVSCodeForPlatform("", "darwin", lookPath)

	require.NoError(t, err)
	assert.Equal(t, vscodeAppBundleBin, path)
	assert.Equal(t, []string{"code", vscodeAppBundleBin}, calls)
}

func TestFindVSCodeForPlatformDoesNotUseTheDarwinAppFallbackOnLinux(t *testing.T) {
	calls := []string{}
	lookPath := func(name string) (string, error) {
		calls = append(calls, name)
		if name == vscodeAppBundleBin {
			return name, nil
		}
		return "", errors.New("not found")
	}

	path, err := findVSCodeForPlatform("", "linux", lookPath)

	require.Error(t, err)
	assert.Equal(t, "code binary not found", err.Error())
	assert.Empty(t, path)
	assert.Equal(t, []string{"code"}, calls)
}

func TestFindVSCode_ResolutionOrder(t *testing.T) {
	t.Run("configured path wins", func(t *testing.T) {
		path, err := New().FindVSCode("/opt/vscode/bin/code")

		require.NoError(t, err)
		assert.Equal(t, "/opt/vscode/bin/code", path)
	})

	t.Run("falls back to PATH", func(t *testing.T) {
		dir := t.TempDir()
		want := writeFakeBinary(t, dir, "code", "#!/bin/sh\nexit 0\n")
		t.Setenv("PATH", dir)

		path, err := New().FindVSCode("")

		require.NoError(t, err)
		assert.Equal(t, want, path)
	})

	t.Run("reports not found", func(t *testing.T) {
		requireNoVSCodeAppBundle(t)
		emptyPATH(t)

		path, err := New().FindVSCode("")

		require.Error(t, err)
		assert.Equal(t, "code binary not found", err.Error())
		assert.Empty(t, path)
	})
}

// The branch probe is optional metadata: a failure means the pane header
// shows no branch, never that the git context is unusable. What the arm
// actually does is *discard* whatever the failing command printed, and that
// is the part worth pinning: a non-zero git still writes to stdout, and
// showing that text as a branch name would be worse than showing none.
//
// The fixture is therefore a git that prints and then fails, not a directory
// that is not a repository. A non-repository makes git exit 128 with empty
// stdout, so `cmd.Output()` has already returned an empty branchOut before
// the arm clears it — a test built that way stays green with
// `branchOut = nil` deleted, which is how this fixture came to be.
//
// The probe is optional even when failure is not a detached HEAD: repository
// corruption or a git error must not make an otherwise valid context unusable.
func TestLocalGitOptionalMetadataDiscardsOutputFromAFailedProbe(t *testing.T) {
	stubGitOnPath(t, "printf 'not-a-branch-name\n'\nexit 1\n")

	branch, origin := localGitOptionalMetadata(t.TempDir())

	assert.Empty(t, branch,
		"a failing probe's stdout must be discarded, not shown to the operator as a branch")
	assert.Empty(t, origin)
}

// The complement, so the emptiness above is not passing for want of git
// working at all.
func TestLocalGitOptionalMetadataReadsBranchAndOriginFromARepository(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "sample@example.com")
	runGit(t, repo, "config", "user.name", "Sample")
	runGit(t, repo, "config", "commit.gpgsign", "false")
	runGit(t, repo, "commit", "-q", "--allow-empty", "-m", "first")
	runGit(t, repo, "remote", "add", "origin", "https://git.example.com/sample/project.git")

	branch, origin := localGitOptionalMetadata(repo)

	assert.NotEmpty(t, branch, "a real repository has a current branch")
	assert.Equal(t, "https://git.example.com/sample/project.git", string(origin))
}
