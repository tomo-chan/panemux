// Package api provides HTTP REST API handlers for panemux.
package api

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os/exec"
	"runtime"

	"github.com/go-chi/chi/v5"

	"panemux/internal/session"
)

type openVSCodeResponse struct {
	Cwd string `json:"cwd"`
}

// PostOpenVSCode opens VSCode at the Git working-tree root of the session's
// current working directory (the directory itself outside a repository).
// When an interactive agent with workdir support is actively working in a
// sibling git worktree for the same repository, panemux opens that worktree's
// root instead and keeps the last valid sibling worktree pinned until the
// pane changes repo context.
// For local sessions it runs: code <dir>
// For SSH sessions it runs: code --remote ssh-remote+<connection> <dir>
func (h *Handler) PostOpenVSCode(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	sess, ok := h.manager.Get(id)
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	cwdGetter, ok := sess.(session.CWDGetter)
	if !ok {
		writeValidationError(w, "this session type does not support CWD detection")
		return
	}

	cwd, err := cwdGetter.GetCWD()
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to get working directory: %v", err), http.StatusInternalServerError)
		return
	}

	cwd = h.resolveSinglePreferredCWD(sess, cwd)

	if !h.validateVSCodeCWD(w, sess, cwd) {
		return
	}

	codePath, err := h.findVSCode()
	if err != nil {
		http.Error(
			w,
			"VSCode (code) not found: install VSCode and run 'Install code command in PATH'",
			http.StatusInternalServerError,
		)
		return
	}

	args, err := vscodeArgs(sess, cwd)
	if err != nil {
		writeValidationError(w, err.Error())
		return
	}

	// Launch VSCode detached — we do not wait for it to exit.
	cmd := exec.Command(codePath, args...)
	if err := cmd.Start(); err != nil {
		http.Error(w, fmt.Sprintf("failed to launch VSCode: %v", err), http.StatusInternalServerError)
		return
	}
	go cmd.Wait() //nolint:errcheck

	writeJSON(w, openVSCodeResponse{Cwd: cwd})
}

// validateVSCodeCWD checks that the CWD is still accessible for local/tmux sessions.
// A shell can remain in a directory after it has been deleted (the inode is kept alive
// by the open CWD reference); passing a deleted path to `code` causes VSCode to open
// files in an unsaved/detached state.
func (h *Handler) validateVSCodeCWD(
	w http.ResponseWriter,
	sess session.Session,
	cwd string,
) bool {
	switch sess.Type() {
	case session.TypeLocal, session.TypeTmux:
		safeCWD, err := sanitizeGitExecDir(cwd)
		if err != nil {
			writeValidationError(w, err.Error())
			return false
		}
		if _, err := h.readDirFn(safeCWD); err != nil && !errors.Is(err, fs.ErrPermission) {
			writeValidationError(w, "working directory no longer exists: "+cwd)
			return false
		}
	}
	return true
}

func vscodeArgs(sess session.Session, cwd string) ([]string, error) {
	switch sess.Type() {
	case session.TypeSSH, session.TypeSSHTmux:
		namer, ok := sess.(session.SSHConnNamer)
		if !ok {
			return nil, errors.New("SSH session missing connection name")
		}
		connName := namer.ConnectionName()
		if !validHostName.MatchString(connName) {
			return nil, errors.New("SSH connection name contains invalid characters")
		}
		return []string{"--remote", "ssh-remote+" + connName, cwd}, nil
	default:
		return []string{cwd}, nil
	}
}

// findVSCode returns the path to the VSCode CLI binary.
func (h *Handler) findVSCode() (string, error) {
	if h.codeBinaryPath != "" {
		return h.codeBinaryPath, nil
	}
	if p, err := exec.LookPath("code"); err == nil {
		return p, nil
	}
	// macOS fallback: bundled binary inside the .app
	if runtime.GOOS == "darwin" { //coverage:exempt darwin-only fallback; the coverage profile is built on Linux
		const appBin = "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"
		//coverage:exempt darwin-only fallback; the coverage profile is built on Linux
		if p, err := exec.LookPath(appBin); err == nil {
			return p, nil
		}
	}
	return "", errors.New("code binary not found")
}
