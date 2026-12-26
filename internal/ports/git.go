package ports

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// GitContext describes the repository state for a working directory.
type GitContext struct {
	Branch    string
	CommonDir string
	OriginURL string
	Repo      string
	Root      string
}

type GitContextErrorCause string

const (
	GitContextCauseNotGitRepo       GitContextErrorCause = "not_git_repo"
	GitContextCauseGitNotInstalled  GitContextErrorCause = "git_not_installed"
	GitContextCauseInvalidCWD       GitContextErrorCause = "invalid_cwd"
	GitContextCauseSSHSessionFailed GitContextErrorCause = "ssh_session_failure"
	GitContextCauseGitMetadata      GitContextErrorCause = "git_metadata_failure"
	GitContextCauseIncomplete       GitContextErrorCause = "incomplete_response"
	GitContextCauseUnknown          GitContextErrorCause = "unknown"
)

type GitContextError struct {
	err          error
	Transport    string
	Operation    string
	CWD          string
	Cause        GitContextErrorCause
	CauseMessage string
	Remediation  string
	RawError     string
	Stderr       string
}

func NewGitContextError(
	transport, operation, cwd string,
	cause GitContextErrorCause,
	err error,
	stderr string,
) *GitContextError {
	causeMessage, remediation := gitContextErrorDefaults(cause)
	raw := ""
	if err != nil {
		raw = strings.TrimSpace(err.Error())
	}
	return &GitContextError{
		Transport:    transport,
		Operation:    operation,
		CWD:          cwd,
		Cause:        cause,
		CauseMessage: causeMessage,
		Remediation:  remediation,
		RawError:     raw,
		Stderr:       strings.TrimSpace(stderr),
		err:          err,
	}
}

func (e *GitContextError) Error() string {
	if e == nil {
		return ""
	}
	if e.RawError != "" {
		return e.RawError
	}
	return fmt.Sprintf("git context inspection failed: %s", e.Cause)
}

func (e *GitContextError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func gitContextErrorDefaults(cause GitContextErrorCause) (string, string) {
	switch cause {
	case GitContextCauseNotGitRepo:
		return "current directory is outside a Git repository",
			"move the pane to a Git repository or worktree directory, or update the pane cwd to the repository root"
	case GitContextCauseGitNotInstalled:
		return "git is not installed or not available in PATH",
			"install Git on the target host and ensure it is available in PATH"
	case GitContextCauseInvalidCWD:
		return "working directory is invalid for Git inspection",
			"set the pane cwd to a valid absolute path without invalid characters"
	case GitContextCauseSSHSessionFailed:
		return "SSH command execution failed before Git context could be resolved",
			"check SSH connectivity, authentication, and remote shell availability"
	case GitContextCauseGitMetadata:
		return "Git repository metadata could not be resolved",
			"verify the repository or worktree is intact and that .git metadata points to valid paths"
	case GitContextCauseIncomplete:
		return "remote Git context command returned incomplete output",
			"check the remote shell environment and rerun Git inspection in the target directory"
	default:
		return "Git context lookup failed for an unknown reason",
			"inspect the raw error and stderr details to determine the next action"
	}
}

func ClassifyGitFailureCause(stderr string, err error) GitContextErrorCause {
	lowerStderr := strings.ToLower(strings.TrimSpace(stderr))
	lowerErr := ""
	if err != nil {
		lowerErr = strings.ToLower(err.Error())
	}

	switch {
	case strings.Contains(lowerStderr, "not a git repository"),
		strings.Contains(lowerStderr, "not git repository"):
		return GitContextCauseNotGitRepo
	case strings.Contains(lowerStderr, "command not found"),
		strings.Contains(lowerStderr, "git: not found"),
		strings.Contains(lowerErr, "command not found"),
		strings.Contains(lowerErr, "git: not found"):
		return GitContextCauseGitNotInstalled
	case strings.Contains(lowerStderr, "not a gitdir"),
		strings.Contains(lowerStderr, "not a git repository:"),
		strings.Contains(lowerStderr, "bad object"),
		strings.Contains(lowerStderr, "invalid gitfile format"),
		strings.Contains(lowerStderr, "unable to read"):
		return GitContextCauseGitMetadata
	default:
		return GitContextCauseUnknown
	}
}

var validGitExecDir = regexp.MustCompile(`^(/[^[:cntrl:]\x00]*)+$`)

// SanitizeGitExecDir validates and cleans the local working directory passed
// to a Git or editor process as its directory or positional argument.
func SanitizeGitExecDir(cwd string) (string, error) {
	if !filepath.IsAbs(cwd) {
		return "", errors.New("working directory must be an absolute path")
	}
	cleaned := filepath.Clean(cwd)
	if !validGitExecDir.MatchString(cleaned) {
		return "", fmt.Errorf("working directory contains invalid characters: %q", cwd)
	}
	return cleaned, nil
}

// PullRequestIssue is one issue a pull request closes. RepositoryOwner and
// RepositoryName are empty when the hosting service does not name them.
type PullRequestIssue struct {
	URL             string
	RepositoryOwner string
	RepositoryName  string
	Number          int
}

// PullRequest is the part of a pull request panemux presents.
type PullRequest struct {
	URL           string
	Title         string
	ClosingIssues []PullRequestIssue
	Number        int
}

// PullRequestQuery is one pull-request lookup on the panemux host. BinaryPath
// is a trusted composition override; empty resolves the hosting CLI from PATH.
// Remote means CWD is on another host, so RepoSpec is required because the
// lookup cannot run inside that remote checkout.
type PullRequestQuery struct {
	BinaryPath string
	Branch     string
	CWD        string
	Fields     string
	RepoSpec   string
	Timeout    time.Duration
	Remote     bool
}

var (
	// ErrPullRequestUnknownJSONField reports a hosting CLI that refused one of
	// the requested output fields before it contacted the host.
	ErrPullRequestUnknownJSONField = errors.New("hosting CLI does not know a requested output field")
	// ErrNoPullRequest is a lookup that found no pull request, or could not run.
	ErrNoPullRequest = errors.New("no pull request")
)

// LocalWorkspaceTools is the panemux host's tool boundary for workspace
// directory reads, Git metadata and editor launching. Implementations own
// filesystem access, process lookup and process execution; callers pass
// validated values as data, never shell text.
type LocalWorkspaceTools interface {
	ReadDir(name string) ([]fs.DirEntry, error)
	GitAvailable() error
	InspectGitContext(cwd string) (GitContext, error)
	LookupPullRequest(context.Context, PullRequestQuery) (PullRequest, error)
	FindVSCode(override string) (string, error)
	LaunchVSCode(binary string, args []string) error
}
