package agmsg

import (
	"context"
	"fmt"
	"panemux/internal/board"
	"panemux/internal/host"
	"regexp"
	"strconv"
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

func validateAgmsgIdentifier(label, value string) error {
	if !validAgmsgIdentifier.MatchString(value) {
		return fmt.Errorf("agmsg: invalid %s %q: must match %s", label, value, validAgmsgIdentifier)
	}
	return nil
}

// RemoteAgmsgClient reads agmsg's scripts on a remote host over the SSH exec
// channel the shared host.Runner already exposes. Writes deliberately have no
// path here: cross-host delivery goes through the host agent's write RPC and
// its sink, so duplicate suppression cannot be bypassed (design FR5).
type RemoteAgmsgClient struct {
	executor  host.Runner
	hostID    string
	agmsgPath string // remote directory containing scripts/api.sh (already ~-expanded)
}

// NewRemoteAgmsgClient returns a client for the agmsg installation rooted
// at agmsgPath on the host identified by hostID, reached through executor.
func NewRemoteAgmsgClient(hostID, agmsgPath string, executor host.Runner) *RemoteAgmsgClient {
	return &RemoteAgmsgClient{hostID: hostID, agmsgPath: agmsgPath, executor: executor}
}

func (c *RemoteAgmsgClient) HostID() string { return c.hostID }

func (c *RemoteAgmsgClient) apiScript() string { return c.agmsgPath + "/scripts/api.sh" }

func (c *RemoteAgmsgClient) Since(ctx context.Context, team, afterID string, limit int) ([]board.Row, error) {
	if err := validateAgmsgIdentifier("team", team); err != nil {
		return nil, err
	}

	args := []string{c.apiScript(), "get", "teams", team, "messages", "--limit", strconv.Itoa(limit)}
	out, err := c.executor.Run(ctx, agmsgExecArguments, args...)
	if err != nil {
		return nil, fmt.Errorf("agmsg api.sh (remote): %w", err)
	}
	return filterRowsAfter(parseAgmsgMessageRows(out, c.HostID()), afterID), nil
}
