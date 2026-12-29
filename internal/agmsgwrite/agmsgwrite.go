// Package agmsgwrite owns the validated public write contract panemux uses
// for operator-installed agmsg. It is shared by the SSH relay adapter and the
// resident host agent so both sides apply the same identifier and body rules.
package agmsgwrite

import (
	"fmt"
	"panemux/internal/board"
	"regexp"
	"strings"
)

// Environment removes caller-pane identity hooks before an agmsg script runs
// and appends the operator's login-shell PATH when the non-login exec PATH is
// too small. It is fixed script text; values never become part of it.
const Environment = `unset BASH_ENV ENV TMUX TMUX_PANE HERDR_ENV HERDR_SOCKET_PATH HERDR_PANE_ID
unset ORCA_TERMINAL_HANDLE CLAUDE_CODE_ENTRYPOINT CODEX_THREAD_ID
export AGMSG_SELF_NAME=off
` + LoginShellPath

// LoginShellPath appends the login shell's PATH when a command agmsg needs is
// not on the current one. An SSH exec channel and a remotely started host
// agent both run as non-login shells whose PATH often omits per-user tools.
const LoginShellPath = `for panemux_cmd in bash sqlite3 tar mktemp node; do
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

var validAgmsgIdentifier = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// ValidBase64 constrains an already base64-encoded message body to its own
// alphabet before it is placed in a shell positional parameter.
var ValidBase64 = regexp.MustCompile(`^[A-Za-z0-9+/]*={0,2}$`)

func ValidateIdentifier(label, value string) error {
	if !validAgmsgIdentifier.MatchString(value) {
		return fmt.Errorf("agmsg: invalid %s %q: must match %s", label, value, validAgmsgIdentifier)
	}
	return nil
}

// CanonicalMessageBody is the body form the pinned agmsg stdin and file
// interfaces store: every trailing LF is removed, while CR, spaces, leading
// LF, and embedded LF remain unchanged.
func CanonicalMessageBody(body string) string {
	return strings.TrimRight(body, "\n")
}

// ValidateMessageBody rejects bytes the shell-variable based public wrapper
// cannot represent unchanged. NUL rejection must happen before execution.
// A body that is empty after agmsg's trailing-LF normalization is terminal
// for the same reason: send.sh refuses it rather than storing a message.
func ValidateMessageBody(body string) error {
	if strings.IndexByte(body, 0) >= 0 {
		return fmt.Errorf("%w: agmsg message body contains unsupported NUL byte", board.ErrUnsupportedMessage)
	}
	if CanonicalMessageBody(body) == "" {
		return fmt.Errorf("%w: agmsg message body is empty after trailing newline normalization", board.ErrUnsupportedMessage)
	}
	return nil
}

func ValidateIdentifiers(team, from, to string) error {
	if err := ValidateIdentifier("team", team); err != nil {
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
