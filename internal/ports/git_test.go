package ports

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewGitContextErrorCarriesContextAndUnwrapsTheCause(t *testing.T) {
	cause := errors.New(" git exited \n") //nolint:revive // trailing newline tests error normalization

	err := NewGitContextError(
		"local",
		"git rev-parse --show-toplevel",
		"/workspace/user/project",
		GitContextCauseNotGitRepo,
		cause,
		" fatal: not a git repository \n",
	)

	require.NotNil(t, err)
	assert.Equal(t, "local", err.Transport)
	assert.Equal(t, "git rev-parse --show-toplevel", err.Operation)
	assert.Equal(t, "/workspace/user/project", err.CWD)
	assert.Equal(t, GitContextCauseNotGitRepo, err.Cause)
	assert.Equal(t, "current directory is outside a Git repository", err.CauseMessage)
	assert.Equal(t,
		"move the pane to a Git repository or worktree directory, or update the pane cwd to the repository root",
		err.Remediation,
	)
	assert.Equal(t, "git exited", err.RawError)
	assert.Equal(t, "fatal: not a git repository", err.Stderr)
	assert.Equal(t, "git exited", err.Error())
	assert.True(t, errors.Is(err, cause))
}

func TestGitContextErrorNilAndFallbackShapes(t *testing.T) {
	var nilErr *GitContextError
	assert.Empty(t, nilErr.Error())
	assert.Nil(t, nilErr.Unwrap())

	err := NewGitContextError("local", "inspect", "/workspace/user/project", GitContextCauseUnknown, nil, "")

	assert.Equal(t, "git context inspection failed: unknown", err.Error())
	assert.Nil(t, err.Unwrap())
}

func TestGitContextErrorDefaults(t *testing.T) {
	tests := []struct {
		cause       GitContextErrorCause
		message     string
		remediation string
	}{
		{
			GitContextCauseNotGitRepo,
			"current directory is outside a Git repository",
			"move the pane to a Git repository or worktree directory, or update the pane cwd to the repository root",
		},
		{
			GitContextCauseGitNotInstalled,
			"git is not installed or not available in PATH",
			"install Git on the target host and ensure it is available in PATH",
		},
		{
			GitContextCauseInvalidCWD,
			"working directory is invalid for Git inspection",
			"set the pane cwd to a valid absolute path without invalid characters",
		},
		{
			GitContextCauseSSHSessionFailed,
			"SSH command execution failed before Git context could be resolved",
			"check SSH connectivity, authentication, and remote shell availability",
		},
		{
			GitContextCauseGitMetadata,
			"Git repository metadata could not be resolved",
			"verify the repository or worktree is intact and that .git metadata points to valid paths",
		},
		{
			GitContextCauseIncomplete,
			"remote Git context command returned incomplete output",
			"check the remote shell environment and rerun Git inspection in the target directory",
		},
		{
			GitContextCauseUnknown,
			"Git context lookup failed for an unknown reason",
			"inspect the raw error and stderr details to determine the next action",
		},
	}

	for _, tt := range tests {
		t.Run(string(tt.cause), func(t *testing.T) {
			err := NewGitContextError("local", "inspect", "/workspace/user/project", tt.cause, nil, "")

			assert.Equal(t, tt.message, err.CauseMessage)
			assert.Equal(t, tt.remediation, err.Remediation)
		})
	}
}

func TestClassifyGitFailureCause(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		err    error
		want   GitContextErrorCause
	}{
		{name: "not a git repository", stderr: "fatal: not a git repository", want: GitContextCauseNotGitRepo},
		{
			name:   "case and whitespace are normalized",
			stderr: "  FATAL: NOT A GIT REPOSITORY\n",
			want:   GitContextCauseNotGitRepo,
		},
		{name: "not git repository spelling", stderr: "fatal: not git repository", want: GitContextCauseNotGitRepo},
		{name: "command not found in stderr", stderr: "git: command not found", want: GitContextCauseGitNotInstalled},
		{name: "git not found in error", err: errors.New("exec: git: not found"), want: GitContextCauseGitNotInstalled},
		{name: "not a gitdir", stderr: "fatal: not a gitdir", want: GitContextCauseGitMetadata},
		{name: "repository metadata unreadable", stderr: "error: unable to read object", want: GitContextCauseGitMetadata},
		{name: "bad object", stderr: "fatal: bad object HEAD", want: GitContextCauseGitMetadata},
		{name: "invalid gitfile", stderr: "fatal: invalid gitfile format", want: GitContextCauseGitMetadata},
		{
			name:   "unknown",
			stderr: "fatal: unexpected failure",
			err:    errors.New("exit status 1"),
			want:   GitContextCauseUnknown,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ClassifyGitFailureCause(tt.stderr, tt.err))
		})
	}
}

func TestSanitizeGitExecDir_ValidAbsolutePath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	require.NoError(t, os.MkdirAll(dir, 0o755))

	got, err := SanitizeGitExecDir(dir)
	require.NoError(t, err)
	assert.Equal(t, dir, got)
}

func TestSanitizeGitExecDirCleansBeforeValidating(t *testing.T) {
	got, err := SanitizeGitExecDir("/workspace/user/project/../project/")

	require.NoError(t, err)
	assert.Equal(t, "/workspace/user/project", got)
}

func TestSanitizeGitExecDir_RejectsRelativePath(t *testing.T) {
	_, err := SanitizeGitExecDir("relative/path")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "absolute")
}

func TestSanitizeGitExecDir_RejectsControlCharacters(t *testing.T) {
	cleaned, err := SanitizeGitExecDir("/tmp/sample\x01project")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "working directory contains invalid characters")
	assert.Empty(t, cleaned)
}
