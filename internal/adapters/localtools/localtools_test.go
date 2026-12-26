package localtools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

func initLocalGitRepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "panemux")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	out, err := exec.Command("git", "init", "-b", "feature/test", dir).CombinedOutput()
	require.NoError(t, err, string(out))
	out, err = exec.Command(
		"git", "-C", dir, "remote", "add", "origin", "git@github-work:example/panemux.git",
	).CombinedOutput()
	require.NoError(t, err, string(out))
	return dir
}

func writeExecutable(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	require.NoError(t, os.Chmod(path, 0o755))
	return path
}

func TestInspectGitContextReadsLocalRepositoryMetadata(t *testing.T) {
	dir := initLocalGitRepo(t)

	ctx, err := New().InspectGitContext(dir)

	require.NoError(t, err)
	assert.Equal(t, "feature/test", ctx.Branch)
	assert.Equal(t, "git@github-work:example/panemux.git", ctx.OriginURL)
	assert.Equal(t, "panemux", ctx.Repo)
	assert.NotEmpty(t, ctx.Root)
	assert.NotEmpty(t, ctx.CommonDir)
}

func TestLookupPullRequestUsesDiscreteArgumentsAndRepositoryOverride(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	gh := writeExecutable(t, "gh", "#!/bin/sh\nprintf '%s\\n' \"$#\" > '"+calls+"'\n"+
		"for arg; do printf '%s\\n' \"$arg\" >> '"+calls+"'; done\n"+
		"echo '{\"url\":\"https://github.com/example/panemux/pull/87\",\"number\":87,"+
		"\"title\":\"PAY-418 retry backoff\",\"closingIssuesReferences\":["+
		"{\"number\":41,\"url\":\"https://github.com/example/payment/issues/41\","+
		"\"repository\":{\"name\":\"payment\",\"owner\":{\"login\":\"example\"}}}]}'\n")

	pr, err := New().LookupPullRequest(context.Background(), ports.PullRequestQuery{
		BinaryPath: gh,
		Branch:     "feature/test",
		CWD:        "/workspace/user/project",
		Fields:     "url,number,title,closingIssuesReferences",
		RepoSpec:   "github.com/example/panemux",
		Timeout:    time.Second,
	})

	require.NoError(t, err)
	assert.Equal(t, 87, pr.Number)
	assert.Equal(t, "https://github.com/example/panemux/pull/87", pr.URL)
	assert.Equal(t, "PAY-418 retry backoff", pr.Title)
	require.Len(t, pr.ClosingIssues, 1)
	assert.Equal(t, 41, pr.ClosingIssues[0].Number)
	assert.Equal(t, "example", pr.ClosingIssues[0].RepositoryOwner)
	assert.Equal(t, "payment", pr.ClosingIssues[0].RepositoryName)
	logged, err := os.ReadFile(calls)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"7",
		"pr",
		"view",
		"feature/test",
		"--json",
		"url,number,title,closingIssuesReferences",
		"--repo",
		"github.com/example/panemux",
	}, strings.Fields(string(logged)))
}

func TestLookupPullRequestReportsUnknownJSONField(t *testing.T) {
	gh := writeExecutable(t, "gh", "#!/bin/sh\necho 'Unknown JSON field: closingIssuesReferences' >&2\nexit 1\n")

	_, err := New().LookupPullRequest(context.Background(), ports.PullRequestQuery{
		BinaryPath: gh,
		Branch:     "feature/test",
		CWD:        t.TempDir(),
		Fields:     "url,number,closingIssuesReferences",
		Timeout:    time.Second,
	})

	require.Error(t, err)
	assert.True(t, errors.Is(err, ports.ErrPullRequestUnknownJSONField))
}

func TestLookupPullRequestRejectsAnEmptyBranch(t *testing.T) {
	emptyPATH(t)

	_, err := New().LookupPullRequest(context.Background(), ports.PullRequestQuery{
		CWD:     "/workspace/user/project",
		Fields:  "url,number",
		Timeout: time.Second,
	})

	require.Error(t, err)
	assert.True(t, errors.Is(err, ports.ErrNoPullRequest))
}

func TestLookupPullRequestReportsAMissingGHBinary(t *testing.T) {
	emptyPATH(t)

	_, err := New().LookupPullRequest(context.Background(), ports.PullRequestQuery{
		Branch:  "feature/test",
		CWD:     "/workspace/user/project",
		Fields:  "url,number",
		Timeout: time.Second,
	})

	require.Error(t, err)
	assert.True(t, errors.Is(err, ports.ErrNoPullRequest))
}

func TestLookupPullRequestUsesTheDefaultTimeoutWhenUnset(t *testing.T) {
	gh := writeExecutable(t, "gh", "#!/bin/sh\n"+
		"echo '{\"url\":\"https://github.com/example/panemux/pull/87\",\"number\":87}'\n")

	pr, err := New().LookupPullRequest(context.Background(), ports.PullRequestQuery{
		BinaryPath: gh,
		Branch:     "feature/test",
		CWD:        t.TempDir(),
		Fields:     "url,number",
	})

	require.NoError(t, err)
	assert.Equal(t, 87, pr.Number)
}

func TestLookupPullRequestRemoteWithoutARepositorySpecDoesNotRunGH(t *testing.T) {
	gh := writeExecutable(t, "gh", "#!/bin/sh\n"+
		"echo '{\"url\":\"https://github.com/example/panemux/pull/87\",\"number\":87}'\n")

	_, err := New().LookupPullRequest(context.Background(), ports.PullRequestQuery{
		BinaryPath: gh,
		Branch:     "feature/test",
		CWD:        "/remote/home/demo/project",
		Fields:     "url,number",
		Timeout:    time.Second,
		Remote:     true,
	})

	require.Error(t, err)
	assert.True(t, errors.Is(err, ports.ErrNoPullRequest))
}

func TestLookupPullRequestFailureShapesReportNoPullRequest(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "gh fails for another reason",
			body: "#!/bin/sh\necho 'no pull requests found' >&2\nexit 1\n",
		},
		{
			name: "gh output is not json",
			body: "#!/bin/sh\necho 'gh: a new release is available'\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gh := writeExecutable(t, "gh", tt.body)

			_, err := New().LookupPullRequest(context.Background(), ports.PullRequestQuery{
				BinaryPath: gh,
				Branch:     "feature/test",
				CWD:        t.TempDir(),
				Fields:     "url,number",
				Timeout:    time.Second,
			})

			require.Error(t, err)
			assert.True(t, errors.Is(err, ports.ErrNoPullRequest))
			assert.False(t, errors.Is(err, ports.ErrPullRequestUnknownJSONField))
		})
	}
}

func TestFindVSCodePrefersTheComposedBinaryOverride(t *testing.T) {
	code := writeExecutable(t, "code", "#!/bin/sh\nexit 0\n")

	got, err := New().FindVSCode(code)

	require.NoError(t, err)
	assert.Equal(t, code, got)
}

func TestLaunchVSCodeStartsTheEditorDetached(t *testing.T) {
	output := filepath.Join(t.TempDir(), "args")
	code := writeExecutable(t, "code", "#!/bin/sh\nprintf '%s\\n' \"$*\" > '"+output+"'\n")

	err := New().LaunchVSCode(code, []string{"/workspace/user/project"})

	require.NoError(t, err)
	require.Eventually(t, func() bool {
		data, readErr := os.ReadFile(output)
		return readErr == nil && strings.TrimSpace(string(data)) == "/workspace/user/project"
	}, 2*time.Second, 10*time.Millisecond)
}

func TestLaunchVSCodeReportsAStartFailure(t *testing.T) {
	err := New().LaunchVSCode(filepath.Join(t.TempDir(), "code-that-was-uninstalled"), nil)

	require.Error(t, err)
}
