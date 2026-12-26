package session

import "panemux/internal/ports"

type GitContextErrorCause = ports.GitContextErrorCause

const (
	GitContextCauseNotGitRepo       = ports.GitContextCauseNotGitRepo
	GitContextCauseGitNotInstalled  = ports.GitContextCauseGitNotInstalled
	GitContextCauseInvalidCWD       = ports.GitContextCauseInvalidCWD
	GitContextCauseSSHSessionFailed = ports.GitContextCauseSSHSessionFailed
	GitContextCauseGitMetadata      = ports.GitContextCauseGitMetadata
	GitContextCauseIncomplete       = ports.GitContextCauseIncomplete
	GitContextCauseUnknown          = ports.GitContextCauseUnknown
)

type GitContextError = ports.GitContextError

func NewGitContextError(
	transport, operation, cwd string,
	cause GitContextErrorCause,
	err error,
	stderr string,
) *GitContextError {
	return ports.NewGitContextError(transport, operation, cwd, cause, err, stderr)
}

func ClassifyGitFailureCause(stderr string, err error) GitContextErrorCause {
	return ports.ClassifyGitFailureCause(stderr, err)
}
