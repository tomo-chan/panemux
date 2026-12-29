package agmsg

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"panemux/internal/board"
	"panemux/internal/host"
	"regexp"
	"strconv"
	"strings"
)

// execArguments forwards arguments through fixed script text; values never become script text.
const execArguments = `exec "$@"`

// Board calls act for other agents, never as the calling session. The pinned
// built-in drivers cannot identify a pane after these markers are removed, so
// self-rename returns before reading/writing durable marks. Keep HOME, PATH and
// storage settings. Child Bash must not restore the markers or opt in at startup.
const agmsgEnvironment = `unset BASH_ENV ENV TMUX TMUX_PANE HERDR_ENV HERDR_SOCKET_PATH HERDR_PANE_ID
unset ORCA_TERMINAL_HANDLE CLAUDE_CODE_ENTRYPOINT CODEX_THREAD_ID
export AGMSG_SELF_NAME=off
` + loginShellPath

// loginShellPath appends the login shell's PATH when a command agmsg needs is
// not on the current one. An SSH exec channel runs a non-login shell whose
// PATH rarely holds a Homebrew, nvm or ~/.local/bin install (issue #537); the
// task launcher looks agents up the same way. The login shell runs the user's
// profile with no input; only the value after the marker line is taken, as
// data, so whatever the profile prints is ignored and nothing is evaluated.
// Appending keeps every command the current PATH already resolves unchanged,
// and ${PATH:+$PATH:} avoids adding a leading empty entry (".") when PATH is
// empty or tripping set -u when PATH is unset.
const loginShellPath = `for panemux_cmd in bash sqlite3 tar mktemp node; do
  command -v "$panemux_cmd" >/dev/null 2>&1 && continue
  panemux_sh=${SHELL:-/bin/sh}
  case ${panemux_sh##*/} in
    csh|tcsh) panemux_sh=/bin/sh ;;
  esac
  case ${panemux_sh##*/} in
    fish) panemux_probe='printf "\n::panemux-login-path "; string join : -- $PATH; printf "\n"' ;;
    *) panemux_probe='printf "\n::panemux-login-path %s\n" "$PATH"' ;;
  esac
  panemux_path=$("$panemux_sh" -lc "$panemux_probe" </dev/null 2>/dev/null | {
    panemux_last=
    while IFS= read -r panemux_line; do
      case $panemux_line in ('::panemux-login-path '*) panemux_last=${panemux_line#'::panemux-login-path '} ;; esac
    done
    printf '%s' "$panemux_last"
  }) || true
  case $panemux_path in :*) panemux_path=${panemux_path#:} ;; esac
  case $panemux_path in ?*) PATH="${PATH:+$PATH:}$panemux_path"; export PATH ;; esac
  break
done
unset panemux_cmd panemux_sh panemux_probe panemux_path panemux_last panemux_line
`

const agmsgExecArguments = agmsgEnvironment + execArguments

// validAgmsgIdentifier constrains team values to the existing safe alphabet.
// From/to use board.ParseIdentity's structured name and BoardID validation before
// they are ever placed in a Runner.Run argument list — the same
// regex-allowlist-then-quote shape internal/session/ssh.go's
// validRemotePath already applies to cwd.
var validAgmsgIdentifier = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// validBase64 constrains an already base64-encoded message body to its own
// alphabet before it is placed in a Runner.Run argument list. A
// message body is arbitrary agent-authored text and cannot be
// regex-allowlisted directly the way an identifier or path can — encoding
// it to a fixed alphabet first, then allowlisting the *encoded* string,
// mirrors validRemotePath's accepted shape for a value that couldn't
// otherwise take it. See docs/security/agent-board.md.
var validBase64 = regexp.MustCompile(`^[A-Za-z0-9+/]*={0,2}$`)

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

func validateAgmsgIdentifier(label, value string) error {
	if !validAgmsgIdentifier.MatchString(value) {
		return fmt.Errorf("agmsg: invalid %s %q: must match %s", label, value, validAgmsgIdentifier)
	}
	return nil
}

var (
	_ board.MessageClient       = (*RemoteAgmsgClient)(nil)
	_ board.MessageMemberLister = (*RemoteAgmsgClient)(nil)
)

// Shell variables cannot represent NUL bytes. Reject before executing a script
// rather than silently sending altered text or breaking own-send ledger hashes.
func validateMessageBody(body string) error {
	if strings.IndexByte(body, 0) >= 0 {
		return fmt.Errorf("%w: agmsg message body contains unsupported NUL byte", board.ErrUnsupportedMessage)
	}
	return nil
}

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

func validateIdentifiers(team, from, to string) error {
	if err := validateAgmsgIdentifier("team", team); err != nil {
		return err
	}
	if _, err := board.ParseIdentity(from); err != nil {
		return fmt.Errorf("agmsg: invalid from: %w", err)
	}
	if _, err := board.ParseIdentity(to); err != nil {
		return fmt.Errorf("agmsg: invalid to: %w", err)
	}
	return nil
}
