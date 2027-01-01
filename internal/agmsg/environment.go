package agmsg

// execArguments forwards arguments through fixed script text; values never become script text.
const execArguments = `exec "$@"`

// Relay and installer calls act for other agents, never as the calling session. The pinned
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
