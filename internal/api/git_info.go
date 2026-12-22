// Package api provides HTTP REST API handlers for panemux.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"panemux/internal/session"
	"panemux/internal/sshconfig"
)

type preferredCWDState struct {
	CommonDir string
	Root      string
}

// gitInfoCacheTTL bounds how long a pane header may show git/PR metadata
// before a background SWR refresh runs. See docs/backend/workspace/sessions.md
// and docs/decisions/ssh-performance.md.
const gitInfoCacheTTL = 30 * time.Second

// activeGitContext pairs a resolved git context with the working directory
// (pane base cwd, or an agent-signaled sibling worktree path) it was
// inspected from.
type activeGitContext struct {
	CWD string
	Ctx session.GitContext
}

var gitExistsFn = func() error {
	_, err := exec.LookPath("git")
	if err != nil {
		return fmt.Errorf("finding git binary: %w", err)
	}
	return nil
}

var prLookupTimeout = 5 * time.Second

type worktreeInfo struct {
	Branch   string `json:"branch,omitempty"`
	Repo     string `json:"repo,omitempty"`
	RepoURL  string `json:"repo_url,omitempty"`
	PRURL    string `json:"pr_url,omitempty"`
	PRNumber int    `json:"pr_number,omitempty"`
}

type gitInfoResponse struct {
	Branch    string         `json:"branch,omitempty"`
	PRURL     string         `json:"pr_url,omitempty"`
	Repo      string         `json:"repo,omitempty"`
	RepoURL   string         `json:"repo_url,omitempty"`
	Worktrees []worktreeInfo `json:"worktrees,omitempty"`
	PRNumber  int            `json:"pr_number,omitempty"`
	IsGit     bool           `json:"is_git"`
}

// GetGitInfo returns git repository information for the session's current working directory.
func (h *Handler) GetGitInfo(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	sess, ok := h.manager.Get(id)
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	resp, _ := h.gitInfoCache.GetOrLoad(
		r.Context(), id, nil,
		func(ctx context.Context, _ gitInfoResponse, _ bool) (gitInfoResponse, bool) {
			return h.computeGitInfo(ctx, sess)
		},
	)
	writeJSON(w, resp)
}

// computeGitInfo resolves a session's current git/PR metadata and reports
// whether the result is stable enough to cache. Transient SSH/timeout errors
// return cacheable=false so a brief link stall does not overwrite a good
// cached entry or poison the cache for 30 s.
func (h *Handler) computeGitInfo(ctx context.Context, sess session.Session) (gitInfoResponse, bool) {
	cwdGetter, ok := sess.(session.CWDGetter)
	if !ok {
		return gitInfoResponse{IsGit: false}, true
	}

	cwd, err := cwdGetter.GetCWD()
	if err != nil {
		return gitInfoResponse{IsGit: false}, false
	}

	err = gitExistsFn()
	if err != nil {
		return gitInfoResponse{IsGit: false}, true
	}

	activeContexts, err := h.resolveActiveGitContexts(sess, cwd)
	if err != nil {
		var gitErr *session.GitContextError
		notGit := errors.As(err, &gitErr) && gitErr.Cause == session.GitContextCauseNotGitRepo
		return gitInfoResponse{IsGit: false}, notGit
	}

	worktrees := h.lookupPRInfoForContexts(ctx, sess, activeContexts)
	primary := worktrees[0]

	return gitInfoResponse{
		IsGit:     true,
		Branch:    primary.Branch,
		Repo:      primary.Repo,
		RepoURL:   primary.RepoURL,
		PRURL:     primary.PRURL,
		PRNumber:  primary.PRNumber,
		Worktrees: worktrees,
	}, ctx.Err() == nil
}

// clearGitInfoCache discards any cached git-info response for a session, so
// a removed or recreated session doesn't serve another session's stale data
// under the same ID.
func (h *Handler) clearGitInfoCache(sessionID string) {
	h.gitInfoCache.Delete(sessionID)
}

// lookupPRInfoForContexts runs an independent PR lookup for each active git
// context concurrently, since each worktree's `gh pr view` call is
// independent network I/O with its own timeout.
func (h *Handler) lookupPRInfoForContexts(
	ctx context.Context, sess session.Session, contexts []activeGitContext,
) []worktreeInfo {
	results := make([]worktreeInfo, len(contexts))
	var wg sync.WaitGroup
	for i, active := range contexts {
		wg.Add(1)
		go func(i int, active activeGitContext) {
			defer wg.Done()
			prURL, prNumber := h.lookupPRInfo(ctx, sess, active.CWD, active.Ctx)
			results[i] = worktreeInfo{
				Branch:   active.Ctx.Branch,
				Repo:     active.Ctx.Repo,
				RepoURL:  h.repoPageURLFromOriginURL(active.Ctx.OriginURL),
				PRURL:    prURL,
				PRNumber: prNumber,
			}
		}(i, active)
	}
	wg.Wait()
	return results
}

// resolveActiveGitContexts returns the git context(s) the pane header should
// show. When the session's active agent has diverged into one or more
// sibling worktrees (same repository, different Root) — e.g. a Claude Task
// subagent that did work in another worktree while the top-level session
// stayed put — those diverged worktrees are returned instead of the pane's
// own base context, exactly as a single diverged worktree has always taken
// priority over the base directory. The base context is returned only when
// nothing has diverged from it. Falls back to a per-session "sticky" set
// remembered from the previous successful resolution when the active-workdir
// lookup transiently fails or returns nothing, so a single flaky poll does
// not make the pane header drop worktrees it was already showing.
func (h *Handler) resolveActiveGitContexts(sess session.Session, cwd string) ([]activeGitContext, error) {
	logScope := h.gitInfoLogScope(sess)

	baseCtx, err := h.inspectGitContextForSession(sess, cwd)
	if err != nil {
		log.Printf("%s", formatGitContextLookupError(logScope, "base context lookup", err))
		return nil, err
	}

	activeGetter, ok := sess.(session.ActiveWorkdirGetter)
	if !ok {
		h.clearPreferredCWDs(sess.ID())
		return []activeGitContext{{CWD: cwd, Ctx: baseCtx}}, nil
	}

	candidates, err := activeGetter.GetActiveWorkdirs()
	if err != nil {
		log.Printf("%s active workdirs lookup failed: %v", logScope, err)
	}
	if err != nil || len(candidates) == 0 {
		candidates = h.recallPreferredCWDs(sess.ID(), baseCtx)
	}

	seenRoots := map[string]bool{baseCtx.Root: true}
	var diverged []activeGitContext
	var accepted []preferredCWDState
	for _, candidate := range candidates {
		ctx, err := h.inspectGitContextForSession(sess, candidate)
		if err != nil {
			log.Printf("%s", formatGitContextLookupError(logScope, "active workdir candidate context lookup", err))
			continue
		}
		if ctx.CommonDir != baseCtx.CommonDir || ctx.Root == baseCtx.Root || seenRoots[ctx.Root] {
			continue
		}
		seenRoots[ctx.Root] = true
		diverged = append(diverged, activeGitContext{CWD: candidate, Ctx: ctx})
		accepted = append(accepted, preferredCWDState{CommonDir: ctx.CommonDir, Root: ctx.Root})
		log.Printf(
			"%s selected active workdir branch transition %q -> %q",
			logScope,
			baseCtx.Branch,
			ctx.Branch,
		)
	}

	if len(accepted) == 0 {
		h.clearPreferredCWDs(sess.ID())
		return []activeGitContext{{CWD: cwd, Ctx: baseCtx}}, nil
	}
	h.rememberPreferredCWDs(sess.ID(), accepted)
	return diverged, nil
}

// resolveSinglePreferredCWD returns the one working directory most relevant
// for an action that can only target a single location (e.g. opening an
// editor): the root of the first sibling worktree signaled by the active
// agent, else the root of the pane's own working tree, else the pane's cwd
// when it is not inside a Git repository.
func (h *Handler) resolveSinglePreferredCWD(sess session.Session, cwd string) string {
	results, err := h.resolveActiveGitContexts(sess, cwd)
	if err != nil || len(results) == 0 {
		return cwd
	}
	return results[0].Ctx.Root
}

func (h *Handler) rememberPreferredCWDs(sessionID string, states []preferredCWDState) {
	h.preferredCWDMu.Lock()
	defer h.preferredCWDMu.Unlock()

	h.preferredCWDBySession[sessionID] = states
}

func (h *Handler) recallPreferredCWDs(sessionID string, baseCtx session.GitContext) []string {
	h.preferredCWDMu.Lock()
	defer h.preferredCWDMu.Unlock()

	states, ok := h.preferredCWDBySession[sessionID]
	if !ok {
		return nil
	}

	var cwds []string
	for _, state := range states {
		if state.CommonDir != baseCtx.CommonDir || state.Root == baseCtx.Root || state.Root == "" {
			continue
		}
		// The root, not the agent's last directory: that subdirectory may be gone.
		cwds = append(cwds, state.Root)
	}
	if len(cwds) == 0 {
		delete(h.preferredCWDBySession, sessionID)
	}
	return cwds
}

func (h *Handler) clearPreferredCWDs(sessionID string) {
	h.preferredCWDMu.Lock()
	defer h.preferredCWDMu.Unlock()

	delete(h.preferredCWDBySession, sessionID)
}

func (h *Handler) gitInfoLogScope(sess session.Session) string {
	return fmt.Sprintf("git info pane=%q type=%q", sess.ID(), sess.Type())
}

func (h *Handler) inspectGitContextForSession(sess session.Session, cwd string) (session.GitContext, error) {
	if getter, ok := sess.(session.GitContextGetter); ok {
		ctx, err := getter.InspectGitContext(cwd)
		if err != nil {
			return session.GitContext{}, fmt.Errorf("inspect session git context: %w", err)
		}
		return ctx, nil
	}
	return h.inspectLocalGitContext(cwd)
}

func (h *Handler) inspectLocalGitContext(cwd string) (session.GitContext, error) {
	safeCWD, err := sanitizeGitExecDir(cwd)
	if err != nil {
		return session.GitContext{}, session.NewGitContextError(
			"local",
			"validate local working directory",
			cwd,
			session.GitContextCauseInvalidCWD,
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
		return session.GitContext{}, err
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
		return session.GitContext{}, err
	}
	commonDirOut = bytes.TrimSpace(commonDirOut)

	branchOut, originOut := localGitOptionalMetadata(safeCWD)
	root := string(toplevelOut)
	return session.GitContext{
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

	cause := session.ClassifyGitFailureCause(stderr, err)
	if cause == session.GitContextCauseUnknown && errors.Is(err, exec.ErrNotFound) {
		cause = session.GitContextCauseGitNotInstalled
	}
	if cause == session.GitContextCauseUnknown {
		cause = session.GitContextCauseGitMetadata
	}

	return nil, session.NewGitContextError("local", operation, originalCWD, cause, err, stderr)
}

var validGitExecDir = regexp.MustCompile(`^(/[^[:cntrl:]\x00]*)+$`)

func sanitizeGitExecDir(cwd string) (string, error) {
	if !filepath.IsAbs(cwd) {
		return "", errors.New("working directory must be an absolute path")
	}
	cleaned := filepath.Clean(cwd)
	if !validGitExecDir.MatchString(cleaned) {
		return "", fmt.Errorf("working directory contains invalid characters: %q", cwd)
	}
	return cleaned, nil
}

func formatGitContextLookupError(logScope, source string, err error) string {
	var ctxErr *session.GitContextError
	if errors.As(err, &ctxErr) {
		return fmt.Sprintf(
			"%s git context lookup failed: source=%q cause=%q remediation=%q transport=%q cwd=%q "+
				`operation=%q stderr=%q raw_error=%q`,
			logScope,
			source,
			ctxErr.CauseMessage,
			ctxErr.Remediation,
			ctxErr.Transport,
			ctxErr.CWD,
			ctxErr.Operation,
			singleLineLogValue(ctxErr.Stderr),
			singleLineLogValue(ctxErr.RawError),
		)
	}

	// Keep a defensive fallback here so future callers that wrap a non-GitContextError
	// still produce an actionable log instead of regressing to a raw `%v` message.
	return fmt.Sprintf(
		`%s git context lookup failed: source=%q cause=%q remediation=%q raw_error=%q`,
		logScope,
		source,
		"Git context lookup failed for an unknown reason",
		"inspect the raw error details to determine the next action",
		singleLineLogValue(err.Error()),
	)
}

func singleLineLogValue(value string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
}

func (h *Handler) findGH() (string, error) {
	if h.ghBinaryPath != "" {
		return h.ghBinaryPath, nil
	}
	path, err := exec.LookPath("gh")
	if err != nil {
		return "", fmt.Errorf("finding gh binary: %w", err)
	}
	return path, nil
}

func (h *Handler) lookupPRInfo(
	ctx context.Context, sess session.Session, cwd string, gitCtx session.GitContext,
) (string, int) {
	_, remote := sess.(session.GitContextGetter)
	return h.lookupPR(ctx, remote, cwd, gitCtx)
}

// lookupPR runs `gh pr view` for gitCtx's branch on the panemux host and
// returns the pull request's URL and number.
func (h *Handler) lookupPR(parent context.Context, remote bool, cwd string, gitCtx session.GitContext) (string, int) {
	pr, err := h.lookupPullRequest(parent, remote, cwd, gitCtx, prBasicFields)
	if err != nil {
		return "", 0
	}
	return strings.TrimSpace(pr.URL), pr.Number
}

// prBasicFields is what a pane header shows of a pull request.
const prBasicFields = "url,number"

// ghPullRequest is the part of `gh pr view --json` output panemux reads.
// closingIssuesReferences is shaped as gh 2.101.0 exports it
// (api/export_pr.go): id, number, url and repository{id, name, owner{id, login}}.
type ghPullRequest struct {
	URL           string `json:"url"`
	Title         string `json:"title"`
	ClosingIssues []struct {
		URL        string `json:"url"`
		Repository struct {
			Name  string `json:"name"`
			Owner struct {
				Login string `json:"login"`
			} `json:"owner"`
		} `json:"repository"`
		Number int `json:"number"`
	} `json:"closingIssuesReferences"`
	Number int `json:"number"`
}

// errGHUnknownJSONField is a `gh pr view` that refused a --json field this
// gh does not have: closingIssuesReferences before gh 2.72.0. gh checks the
// fields before it contacts GitHub, and fails the whole call.
var errGHUnknownJSONField = errors.New("gh does not know a requested --json field")

// errNoPullRequest is a lookup that found no pull request, or could not run.
var errNoPullRequest = errors.New("no pull request")

// lookupPullRequest runs `gh pr view --json <fields>` for gitCtx's branch on
// the panemux host. remote is whether cwd is on another host, where `gh`
// cannot run inside it: the repository is then named from its origin URL,
// and without one there is no lookup. The error is errGHUnknownJSONField
// when gh refused a field, and errNoPullRequest otherwise.
func (h *Handler) lookupPullRequest(
	parent context.Context, remote bool, cwd string, gitCtx session.GitContext, fields string,
) (ghPullRequest, error) {
	if gitCtx.Branch == "" {
		return ghPullRequest{}, errNoPullRequest
	}

	ghPath, err := h.findGH()
	if err != nil {
		return ghPullRequest{}, errNoPullRequest
	}

	timeout := prLookupTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(
		ctx,
		ghPath,
		"pr",
		"view",
		gitCtx.Branch,
		"--json",
		fields,
	)
	if repoSpec := h.repoSpecFromOriginURL(gitCtx.OriginURL); repoSpec != "" {
		cmd.Args = append(cmd.Args, "--repo", repoSpec)
	} else if remote {
		// Remote SSH-backed sessions may point at repositories that do not exist
		// on the local filesystem. Without an origin-derived repo spec, `gh`
		// cannot resolve PR metadata for that remote-only checkout.
		return ghPullRequest{}, errNoPullRequest
	} else {
		cmd.Dir = cwd
	}
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && strings.Contains(string(exitErr.Stderr), "Unknown JSON field") {
			return ghPullRequest{}, errGHUnknownJSONField
		}
		return ghPullRequest{}, errNoPullRequest
	}

	var resp ghPullRequest
	if err := json.Unmarshal(out, &resp); err != nil {
		return ghPullRequest{}, errNoPullRequest
	}
	return resp, nil
}

func repoSpecFromOriginURL(origin string) string {
	host, path := repoHostAndPathFromOriginURL(origin)
	if host == "" || path == "" {
		return ""
	}
	return host + "/" + path
}

func (h *Handler) repoSpecFromOriginURL(origin string) string {
	host, path, scpStyle := repoHostAndPathFromOriginURLDetailed(origin)
	if host == "" || path == "" {
		return ""
	}
	if scpStyle {
		host = h.resolveSSHConfigHostAlias(host)
	}
	return host + "/" + path
}

func repoPageURLFromOriginURL(origin string) string {
	host, path := repoHostAndPathFromOriginURL(origin)
	if host == "" || path == "" {
		return ""
	}
	return "https://" + host + "/" + path
}

func (h *Handler) repoPageURLFromOriginURL(origin string) string {
	host, path, scpStyle := repoHostAndPathFromOriginURLDetailed(origin)
	if host == "" || path == "" {
		return ""
	}
	if scpStyle {
		host = h.resolveSSHConfigHostAlias(host)
	}
	return "https://" + host + "/" + path
}

func (h *Handler) resolveSSHConfigHostAlias(host string) string {
	hosts, err := sshconfig.ParseHosts(h.sshConfigPath)
	if err != nil {
		log.Printf("parse ssh config for repo URL alias resolution failed: %v", err)
		return host
	}
	for _, candidate := range hosts {
		if candidate.Name == host {
			if candidate.Hostname != "" {
				return candidate.Hostname
			}
			//coverage:exempt ParseHosts defaults an empty Hostname to the alias name, so this arm cannot execute
			return host
		}
	}
	return host
}

func repoHostAndPathFromOriginURL(origin string) (string, string) {
	host, path, _ := repoHostAndPathFromOriginURLDetailed(origin)
	return host, path
}

func repoHostAndPathFromOriginURLDetailed(origin string) (string, string, bool) {
	trimmed := strings.TrimSpace(strings.TrimSuffix(origin, ".git"))
	if trimmed == "" {
		return "", "", false
	}
	if strings.HasPrefix(trimmed, "git@") {
		hostPath := strings.TrimPrefix(trimmed, "git@")
		parts := strings.SplitN(hostPath, ":", 2)
		if len(parts) != 2 {
			return "", "", false
		}
		host := strings.TrimSpace(parts[0])
		path := strings.TrimPrefix(strings.TrimSpace(parts[1]), "/")
		if host == "" || path == "" {
			return "", "", false
		}
		return host, path, true
	}

	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", "", false
	}
	host := u.Hostname()
	path := strings.TrimPrefix(u.Path, "/")
	if host == "" || path == "" {
		return "", "", false
	}
	return host, path, false
}
