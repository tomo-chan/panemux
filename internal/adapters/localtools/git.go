package localtools

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"

	"panemux/internal/ports"
)

// GitAvailable reports whether the git binary can be resolved on the panemux host.
func (Tools) GitAvailable() error {
	_, err := exec.LookPath("git")
	if err != nil {
		return fmt.Errorf("finding git binary: %w", err)
	}
	return nil
}

// InspectGitContext resolves Git metadata for a local working directory.
func (Tools) InspectGitContext(cwd string) (ports.GitContext, error) {
	safeCWD, err := ports.SanitizeGitExecDir(cwd)
	if err != nil {
		return ports.GitContext{}, newLocalGitContextError(
			"validate local working directory",
			cwd,
			ports.GitContextCauseInvalidCWD,
			err,
			"",
		)
	}

	toplevelOut, err := runLocalGitContextCommand(
		safeCWD,
		cwd,
		"git rev-parse --show-toplevel",
		"rev-parse",
		"--show-toplevel",
	)
	if err != nil {
		return ports.GitContext{}, err
	}
	toplevelOut = bytes.TrimSpace(toplevelOut)

	commonDirOut, err := runLocalGitContextCommand(
		safeCWD,
		cwd,
		"git rev-parse --path-format=absolute --git-common-dir",
		"rev-parse",
		"--path-format=absolute",
		"--git-common-dir",
	)
	if err != nil {
		return ports.GitContext{}, err
	}
	commonDirOut = bytes.TrimSpace(commonDirOut)

	branchOut, originOut := localGitOptionalMetadata(safeCWD)
	root := string(toplevelOut)
	return ports.GitContext{
		Branch:    string(branchOut),
		CommonDir: string(commonDirOut),
		OriginURL: string(originOut),
		Repo:      filepath.Base(root),
		Root:      root,
	}, nil
}

func localGitOptionalMetadata(safeCWD string) ([]byte, []byte) {
	branchCmd := exec.Command("git", "branch", "--show-current")
	branchCmd.Dir = safeCWD
	branchOut, err := branchCmd.Output()
	if err != nil {
		// Detached HEAD returns non-zero for --show-current. Treat that as
		// a valid git context with an empty branch instead of a fatal error.
		branchOut = nil
	}
	branchOut = bytes.TrimSpace(branchOut)

	originCmd := exec.Command("git", "config", "--get", "remote.origin.url")
	originCmd.Dir = safeCWD
	originOut, err := originCmd.Output()
	if err != nil {
		originOut = nil
	}
	originOut = bytes.TrimSpace(originOut)
	return branchOut, originOut
}

func runLocalGitContextCommand(safeCWD, originalCWD, operation string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = safeCWD
	out, err := cmd.Output()
	if err == nil {
		return out, nil
	}

	stderr := ""
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		stderr = string(exitErr.Stderr)
	}

	cause := ports.ClassifyGitFailureCause(stderr, err)
	if cause == ports.GitContextCauseUnknown && errors.Is(err, exec.ErrNotFound) {
		cause = ports.GitContextCauseGitNotInstalled
	}
	if cause == ports.GitContextCauseUnknown {
		cause = ports.GitContextCauseGitMetadata
	}

	return nil, newLocalGitContextError(operation, originalCWD, cause, err, stderr)
}

func newLocalGitContextError(
	operation string,
	cwd string,
	cause ports.GitContextErrorCause,
	err error,
	stderr string,
) *ports.GitContextError {
	return ports.NewGitContextError( //nolint:wrapcheck // the constructor adds operation, cwd, and cause
		"local", operation, cwd, cause, err, stderr,
	)
}
