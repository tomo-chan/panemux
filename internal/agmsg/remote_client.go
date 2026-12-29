package agmsg

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"panemux/internal/agmsgwrite"
	"panemux/internal/board"
	"panemux/internal/host"
	"strconv"
)

// execArguments forwards arguments through fixed script text; values never become script text.
const execArguments = `exec "$@"`

// Board calls act for other agents, never as the calling session. The shared
// write contract owns the fixed environment text and validation rules.
const agmsgEnvironment = agmsgwrite.Environment
const loginShellPath = agmsgwrite.LoginShellPath

var validBase64 = agmsgwrite.ValidBase64

func validateAgmsgIdentifier(label, value string) error {
	return agmsgwrite.ValidateIdentifier(label, value) //nolint:wrapcheck // transparent shared validation contract
}

func validateMessageBody(body string) error {
	return agmsgwrite.ValidateMessageBody(body) //nolint:wrapcheck // transparent shared validation contract
}

func validateIdentifiers(team, from, to string) error {
	return agmsgwrite.ValidateIdentifiers(team, from, to) //nolint:wrapcheck // transparent shared validation contract
}

const agmsgExecArguments = agmsgEnvironment + execArguments

// sendBase64WrapperScript is a fixed script string, never built from
// tainted input: every piece of caller-supplied data ($1 through $5) is
// delivered as a separate, already-quoted shell positional parameter by
// Runner.Run/quoteArgs, never interpolated into this script text.
// Decode before invoking the public --body - interface so option-like bodies
// remain stdin data. Command substitution retains upstream's trailing-newline
// normalization, and a decode failure prevents sending.
const sendBase64WrapperScript = `send="$1"; team="$2"; from="$3"; to="$4"; ` +
	`body=$(printf '%s' "$5" | base64 -d) && printf '%s' "$body" | "$send" "$team" "$from" "$to" --body - --force`

// sendBase64WrapperScriptName is the dummy $0 value passed to the `sh -c`
// invocation that runs sendBase64WrapperScript — it becomes the script's
// $0, never inspected by the script itself, only present because `sh -c`
// requires a name argument before the real positional parameters ($1..$5).
const sendBase64WrapperScriptName = "board-send"

var (
	_ board.MessageClient       = (*RemoteAgmsgClient)(nil)
	_ board.MessageMemberLister = (*RemoteAgmsgClient)(nil)
)

// RemoteAgmsgClient runs agmsg's scripts on a remote host over the SSH exec
// channel the shared host.Runner already exposes.
type RemoteAgmsgClient struct {
	executor  host.Runner
	hostID    string
	agmsgPath string // remote directory containing scripts/api.sh, scripts/send.sh (already ~-expanded)
}

// NewRemoteAgmsgClient returns a client for the agmsg installation rooted
// at agmsgPath on the host identified by hostID, reached through executor.
func NewRemoteAgmsgClient(hostID, agmsgPath string, executor host.Runner) *RemoteAgmsgClient {
	return &RemoteAgmsgClient{hostID: hostID, agmsgPath: agmsgPath, executor: executor}
}

func (c *RemoteAgmsgClient) HostID() string { return c.hostID }

func (c *RemoteAgmsgClient) apiScript() string  { return c.agmsgPath + "/scripts/api.sh" }
func (c *RemoteAgmsgClient) sendScript() string { return c.agmsgPath + "/scripts/send.sh" }

// Send always passes --force (via sendBase64WrapperScript's fixed
// --force tail) — see docs/backend/agent-board/agmsg.md's Integration with
// agmsg section for why every board-originated send does.
func (c *RemoteAgmsgClient) Send(ctx context.Context, team, from, to, body string) error {
	if err := validateMessageBody(body); err != nil {
		return err
	}
	if err := validateIdentifiers(team, from, to); err != nil {
		return err
	}

	encoded := base64.StdEncoding.EncodeToString([]byte(body))
	//coverage:exempt StdEncoding always emits this alphabet; retain the defensive allowlist at the command sink
	if !validBase64.MatchString(encoded) {
		return errors.New("agmsg: encoded body failed base64 allowlist validation")
	}

	args := []string{
		"sh", "-c", sendBase64WrapperScript, sendBase64WrapperScriptName,
		c.sendScript(), team, from, to, encoded,
	}
	if _, err := c.executor.Run(ctx, agmsgExecArguments, args...); err != nil {
		return fmt.Errorf("agmsg send.sh (remote): %w", err)
	}
	return nil
}

func (c *RemoteAgmsgClient) messagesPage(ctx context.Context, team, beforeID string, limit int) ([]board.Row, error) {
	if err := validateAgmsgIdentifier("team", team); err != nil {
		return nil, err
	}

	args := []string{c.apiScript(), "get", "teams", team, "messages", "--limit", strconv.Itoa(limit)}
	if beforeID != "" {
		args = append(args, "--before-id", beforeID)
	}
	out, err := c.executor.Run(ctx, agmsgExecArguments, args...)
	if err != nil {
		return nil, fmt.Errorf("agmsg api.sh (remote): %w", err)
	}
	return parseAgmsgMessageRows(out, c.HostID()), nil
}

func (c *RemoteAgmsgClient) MessagesBefore(ctx context.Context, team, beforeID string, limit int) ([]board.Row, error) {
	return c.messagesPage(ctx, team, beforeID, limit)
}

func (c *RemoteAgmsgClient) Since(ctx context.Context, team, afterID string, limit int) ([]board.Row, error) {
	rows, err := c.messagesPage(ctx, team, "", limit)
	if err != nil {
		return nil, err
	}
	return filterRowsAfter(rows, afterID), nil
}

func (c *RemoteAgmsgClient) Members(ctx context.Context, team string) ([]string, error) {
	if err := validateAgmsgIdentifier("team", team); err != nil {
		return nil, err
	}
	out, err := c.executor.Run(ctx, agmsgExecArguments, c.apiScript(), "get", "teams", team, "members")
	if err != nil {
		return nil, fmt.Errorf("agmsg api.sh members (remote): %w", err)
	}
	return parseAgmsgMemberNames(out), nil
}
