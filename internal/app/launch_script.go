package app

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// MaxPromptBytes bounds a task's first instruction. It becomes one argument
// of the agent process, and Linux refuses a single argument over 128 KiB.
const MaxPromptBytes = 32 << 10

// launchScriptTemplate starts an agent in a detached tmux session. It answers
// with one "::panemux-launch ok" or "::panemux-launch error <code>" line and
// always exits 0, so a refusal is told apart from a broken connection. The
// template is host-visible security boundary code: request values travel only
// in quoted heredocs, the session ID and tmux name are panemux-validated
// single-quoted values, and the tmux command itself is fixed. See
// docs/security/tasks.md.
const launchScriptTemplate = `set -u
say() { printf '::panemux-launch %s\n' "$1"; }
agent='{{AGENT}}'
mode='{{MODE}}'
reuse='{{REUSE}}'
sid='{{SESSION_ID}}'
name='{{TMUX_SESSION}}'
cwd=$(cat <<'PANEMUX_CWD_{{TAG}}'
{{CWD}}
PANEMUX_CWD_{{TAG}}
)
command -v tmux >/dev/null 2>&1 || { say 'error no-tmux'; exit 0; }
cd -- "$cwd" 2>/dev/null || { say 'error no-cwd'; exit 0; }
bin=$(command -v "$agent" 2>/dev/null)
case $bin in
/*) ;;
*) bin=$("${SHELL:-/bin/sh}" -lc "command -v $agent" </dev/null 2>/dev/null | tail -n 1) ;;
esac
case $bin in
/*) ;;
*) say "error no-$agent"; exit 0 ;;
esac
[ -f "$bin" ] && [ -x "$bin" ] || { say "error no-$agent"; exit 0; }
{{AGENT_COMMANDS}}
login= shpath=
case ${SHELL:-} in
/*)
  case ${SHELL##*/} in
  bash|zsh|sh)
    shpath=$(command -v sh 2>/dev/null)
    case $shpath in
    /*) [ -f "$SHELL" ] && [ -x "$SHELL" ] && login=$SHELL ;;
    esac
    ;;
  esac
  ;;
esac
start='login=$1 shpath=$2 cmd=$3 f=$4 mark=$5
shift 5
if [ -n "$f" ]; then
  p=$(cat -- "$f"); rm -f -- "$f"
  set -- "$p" "$2" "$3" "$4"
fi
[ -n "$login" ] || exec sh -c "$cmd" sh "$@"
vars="PANEMUX_LAUNCH_SH PANEMUX_LAUNCH_CMD PANEMUX_LAUNCH_MARK PANEMUX_TASK_LAUNCH"
vars="$vars PANEMUX_LAUNCH_1 PANEMUX_LAUNCH_2 PANEMUX_LAUNCH_3 PANEMUX_LAUNCH_4"
PANEMUX_LAUNCH_SH=$shpath PANEMUX_LAUNCH_MARK=$mark PANEMUX_TASK_LAUNCH=1
PANEMUX_LAUNCH_CMD="rm -f -- \"\$PANEMUX_LAUNCH_MARK\"; unset $vars; $cmd"
PANEMUX_LAUNCH_1=$1 PANEMUX_LAUNCH_2=$2 PANEMUX_LAUNCH_3=$3 PANEMUX_LAUNCH_4=${4-}
export $vars
c="exec \"\$PANEMUX_LAUNCH_SH\" -c \"\$PANEMUX_LAUNCH_CMD\" sh"
c="$c \"\$PANEMUX_LAUNCH_1\" \"\$PANEMUX_LAUNCH_2\" \"\$PANEMUX_LAUNCH_3\" \"\$PANEMUX_LAUNCH_4\""
exec "$login" -lic "$c"'
wait_handover() {
  [ -n "$mark" ] || return 0
  case $pane in
  %[0-9]*)
    case ${pane#%} in
    *[!0-9]*) pane='' ;;
    esac
    ;;
  *) pane='' ;;
  esac
  i=0
  while [ -e "$mark" ]; do
    [ -n "$pane" ] && [ "$(tmux display-message -p -t "$pane" '#{pane_dead}' 2>/dev/null)" = 0 ] || break
    [ "$i" -ge {{HANDOVER_TENTHS}} ] && break
    if sleep 0.1 2>/dev/null; then
      i=$((i + 1))
    else
      sleep 1
      i=$((i + 10))
    fi
  done
  if [ -e "$mark" ]; then
    [ -n "$pane" ] && tmux kill-pane -t "$pane" 2>/dev/null || true
    rm -f -- "$mark"
    say 'error shell-no-handover'
    return 1
  fi
  return 0
}
use_window=no
if tmux has-session -t "=$name" 2>/dev/null; then
  if [ "$mode" = resume ] && [ "$reuse" = yes ]; then
    use_window=yes
  else
    say 'error tmux-exists'
    exit 0
  fi
fi
f=''
if [ "$mode" != resume ]; then
  umask 077
  f=$(mktemp "${TMPDIR:-/tmp}/panemux-task.XXXXXXXX" 2>/dev/null) || { say 'error prompt-file'; exit 0; }
  cat >"$f" <<'PANEMUX_PROMPT_{{TAG}}'
{{PROMPT}}
PANEMUX_PROMPT_{{TAG}}
fi
mark=''
if [ -n "$login" ]; then
  umask 077
  mark=$(mktemp "${TMPDIR:-/tmp}/panemux-handover.XXXXXXXX" 2>/dev/null) || {
    [ -n "$f" ] && rm -f -- "$f"
    say 'error prompt-file'
    exit 0
  }
fi
if [ "$use_window" = yes ]; then
  pane=$(tmux new-window -t "=$name:" -P -F '#{pane_id}' -- \
    sh -c "$start" sh "$login" "$shpath" "$resume" '' "$mark" "$cwd" "$bin" "$sid" 2>/dev/null)
elif [ "$mode" = resume ]; then
  pane=$(tmux new-session -d -s "$name" -P -F '#{pane_id}' -- \
    sh -c "$start" sh "$login" "$shpath" "$resume" '' "$mark" "$cwd" "$bin" "$sid" 2>/dev/null)
else
  pane=$(tmux new-session -d -s "$name" -P -F '#{pane_id}' -- \
    sh -c "$start" sh "$login" "$shpath" "$run" "$f" "$mark" '' "$bin" "$sid" "$cwd" 2>/dev/null)
fi || {
  [ -n "$f" ] && rm -f -- "$f"
  [ -n "$mark" ] && rm -f -- "$mark"
  say 'error tmux-failed'
  exit 0
}
if wait_handover; then
  say ok
fi
`

// LaunchMode selects the agent operation a launch script performs.
type LaunchMode string

// The launch script modes.
const (
	LaunchNew    LaunchMode = "new"
	LaunchResume LaunchMode = "resume"
)

// LaunchParams are the validated identity and input values one launch script
// carries. HandoverTenths is a test hook: zero uses the production handover
// wait.
type LaunchParams struct {
	Agent          string
	Mode           LaunchMode
	SessionID      string
	TmuxSession    string
	CWD            string
	Prompt         string
	Tag            string
	ReuseSession   bool
	HandoverTenths int
}

// defaultHandoverTenths gives a login shell's rc files 5 s to hand over.
const defaultHandoverTenths = 50

var (
	validTmuxSessionName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)
	validHeredocTag      = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// BuildScript checks every value that goes into the script and fills the
// composed template. It refuses with ErrInvalidLaunch rather than escaping.
func (c *LaunchComposer) BuildScript(p LaunchParams) (string, error) {
	if err := c.checkSessionID(p); err != nil {
		return "", err
	}
	if !validTmuxSessionName.MatchString(p.TmuxSession) {
		return "", fmt.Errorf("%w: tmux session name %q", ErrInvalidLaunch, p.TmuxSession)
	}
	if !validHeredocTag.MatchString(p.Tag) {
		return "", fmt.Errorf("%w: heredoc tag", ErrInvalidLaunch)
	}
	if err := c.validateRemotePath("working directory", p.CWD); err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidLaunch, err)
	}
	promptEnd := "PANEMUX_PROMPT_" + p.Tag
	if p.Mode == LaunchNew {
		if err := validatePrompt(p.Prompt); err != nil {
			return "", err
		}
		for _, line := range strings.Split(p.Prompt, "\n") {
			if line == promptEnd {
				return "", fmt.Errorf("%w: the prompt contains its own terminator line", ErrInvalidLaunch)
			}
		}
	}
	return strings.NewReplacer(
		"{{AGENT}}", p.Agent,
		"{{MODE}}", string(p.Mode),
		"{{REUSE}}", reuseWord(p.ReuseSession),
		"{{HANDOVER_TENTHS}}", strconv.Itoa(handoverTenths(p)),
		"{{SESSION_ID}}", p.SessionID,
		"{{TMUX_SESSION}}", p.TmuxSession,
		"{{TAG}}", p.Tag,
		"{{CWD}}", p.CWD,
		"{{PROMPT}}", p.Prompt,
	).Replace(c.script), nil
}

// checkSessionID checks the session ID against the driver's own launch or
// resume rule.
func (c *LaunchComposer) checkSessionID(p LaunchParams) error {
	if p.Mode == LaunchNew {
		driver, ok := c.launch[p.Agent]
		switch {
		case !ok:
			return fmt.Errorf("%w: agent %q cannot be launched", ErrInvalidLaunch, p.Agent)
		case !driver.ValidNewSessionID(p.SessionID):
			return fmt.Errorf("%w: session ID %q is not one a new %s task is given", ErrInvalidLaunch, p.SessionID, p.Agent)
		}
		return nil
	}
	driver, ok := c.resume[p.Agent]
	switch {
	case !ok:
		return fmt.Errorf("%w: agent %q cannot be resumed", ErrInvalidLaunch, p.Agent)
	case !driver.ValidResumeSessionID(p.SessionID):
		return fmt.Errorf("%w: session ID %q is not one %s resumes", ErrInvalidLaunch, p.SessionID, p.Agent)
	}
	return nil
}

func reuseWord(reuse bool) string {
	if reuse {
		return "yes"
	}
	return "no"
}

func validatePrompt(prompt string) error {
	switch {
	case strings.TrimSpace(prompt) == "":
		return fmt.Errorf("%w: the prompt is empty", ErrInvalidLaunch)
	case len(prompt) > MaxPromptBytes:
		return fmt.Errorf("%w: the prompt is longer than %d bytes", ErrInvalidLaunch, MaxPromptBytes)
	case strings.ContainsRune(prompt, 0):
		return fmt.Errorf("%w: the prompt contains a NUL character", ErrInvalidLaunch)
	}
	return nil
}

// normalizePrompt is what a launch sends: line endings as LF and the
// surrounding blank space dropped, since the heredoc cannot carry a trailing
// newline anyway.
func normalizePrompt(prompt string) string {
	return strings.TrimSpace(strings.ReplaceAll(prompt, "\r\n", "\n"))
}

// ParseOutput finds the launch script's answer. Anything else the host
// printed — a login banner, a profile's echo — is ignored.
func (c *LaunchComposer) ParseOutput(out []byte) error {
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		answer, ok := strings.CutPrefix(scanner.Text(), "::panemux-launch ")
		if !ok {
			continue
		}
		if answer == "ok" {
			return nil
		}
		if code, isErr := strings.CutPrefix(answer, "error "); isErr {
			return c.errorForCode(code)
		}
	}
	return errors.New("the host did not answer the launch")
}

func handoverTenths(p LaunchParams) int {
	if p.HandoverTenths > 0 {
		return p.HandoverTenths
	}
	return defaultHandoverTenths
}
