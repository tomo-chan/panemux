package localtools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"panemux/internal/ports"
)

// findGH returns the GitHub CLI binary path, preferring a trusted composition override.
func (Tools) findGH(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	path, err := exec.LookPath("gh")
	if err != nil {
		return "", fmt.Errorf("finding gh binary: %w", err)
	}
	return path, nil
}

// ghPullRequest is the wire shape of `gh pr view --json` output panemux reads.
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

// LookupPullRequest runs `gh pr view --json <fields>` on the panemux host.
// Values arrive as discrete argv entries; no shell interprets them.
func (t Tools) LookupPullRequest(
	parent context.Context, query ports.PullRequestQuery,
) (ports.PullRequest, error) {
	if query.Branch == "" {
		return ports.PullRequest{}, ports.ErrNoPullRequest
	}

	ghPath, err := t.findGH(query.BinaryPath)
	if err != nil {
		return ports.PullRequest{}, ports.ErrNoPullRequest
	}

	timeout := query.Timeout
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
		query.Branch,
		"--json",
		query.Fields,
	)
	if query.RepoSpec != "" {
		cmd.Args = append(cmd.Args, "--repo", query.RepoSpec)
	} else if query.Remote {
		// Remote SSH-backed sessions may point at repositories that do not exist
		// on the local filesystem. Without an origin-derived repo spec, `gh`
		// cannot resolve PR metadata for that remote-only checkout.
		return ports.PullRequest{}, ports.ErrNoPullRequest
	} else {
		cmd.Dir = query.CWD
	}
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && strings.Contains(string(exitErr.Stderr), "Unknown JSON field") {
			return ports.PullRequest{}, ports.ErrPullRequestUnknownJSONField
		}
		return ports.PullRequest{}, ports.ErrNoPullRequest
	}

	var resp ghPullRequest
	if err := json.Unmarshal(out, &resp); err != nil {
		return ports.PullRequest{}, ports.ErrNoPullRequest
	}
	return pullRequestFromGH(resp), nil
}

func pullRequestFromGH(resp ghPullRequest) ports.PullRequest {
	pr := ports.PullRequest{
		URL:    resp.URL,
		Title:  resp.Title,
		Number: resp.Number,
	}
	for _, issue := range resp.ClosingIssues {
		pr.ClosingIssues = append(pr.ClosingIssues, ports.PullRequestIssue{
			URL:             issue.URL,
			RepositoryOwner: issue.Repository.Owner.Login,
			RepositoryName:  issue.Repository.Name,
			Number:          issue.Number,
		})
	}
	return pr
}
