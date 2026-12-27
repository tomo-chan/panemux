// Package urlopen owns the browser-open shim policy and shell snippets
// installed into panes by the composed terminal environment port.
package urlopen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"panemux/internal/cachedir"
	"panemux/internal/ports"
)

// BrowserOpenOSCIdent is the private OSC identifier the browser shim uses to
// hand a URL back to the panemux frontend. The frontend consumes the sequence
// with xterm's parser.registerOscHandler, so it never reaches the screen.
// Keep it in sync with BROWSER_OPEN_OSC_IDENT in the frontend.
const BrowserOpenOSCIdent = 7373

const (
	browserShimPrimaryName = "panemux-open"
	// browserShimCacheSubdir is appended to the user cache directory
	// locally, and to $HOME/.cache remotely.
	browserShimCacheSubdir = "panemux/bin"
)

// browserShimAliases shadow the openers a CLI reaches for when it ignores
// $BROWSER. Both fall through to the real binary for anything that is not a
// bare http(s) URL, so `xdg-open file.pdf` and `open -a Safari …` behave
// exactly as they would without panemux.
var browserShimAliases = []string{"xdg-open", "open"}

// browserShimScript is a fixed, non-tainted POSIX shell script: no
// caller-supplied value is ever interpolated into it. It turns a
// browser-open request made on the pane's host into an OSC sequence written
// to the pane's terminal, which reaches panemux over the PTY stream that
// already exists. See docs/security/preview-and-urls.md "Browser-open interception".
const browserShimScript = `#!/bin/sh
# panemux browser shim. A browser-open request made on this host is handed to
# the browser showing the panemux dashboard instead of being opened here.
if [ "$#" -eq 1 ]; then
	case "$1" in
	http://*|https://*)
		if [ "${PANEMUX_SHIM_TMUX:-}" = 1 ] && [ -n "${TMUX:-}" ] && [ -n "${TMUX_PANE:-}" ]; then
			# Only panes in sessions created with panemux's opt-in inherit
			# this marker. Do not change a server or window-wide default.
			tmux set-option -p -t "$TMUX_PANE" allow-passthrough on >/dev/null 2>&1 || :
			if printf '\033Ptmux;\033\033]7373;panemux-open;%s\a\033\\' "$1" 2>/dev/null >"${PANEMUX_SHIM_TTY:-/dev/tty}"; then
				exit 0
			fi
		elif printf '\033]7373;panemux-open;%s\a' "$1" 2>/dev/null >"${PANEMUX_SHIM_TTY:-/dev/tty}"; then
			exit 0
		fi
		;;
	esac
fi

# Anything else must behave exactly as it would without panemux.
name=${0##*/}
if [ "$name" = "panemux-open" ]; then
	name=xdg-open
fi
if [ -n "${PANEMUX_SHIM_FALLBACK_PATH:-}" ]; then
	PATH=$PANEMUX_SHIM_FALLBACK_PATH
	export PATH
fi
target=$(command -v "$name" 2>/dev/null) || exit 0
[ -n "$target" ] || exit 0
case "$target" in
"${0%/*}"/*) exit 0 ;;
esac
exec "$target" "$@"
`

// BrowserShim is the preview/URL component's pane-environment implementation.
// It is immutable; replacing it replaces the behavior of sessions created
// afterwards.
type BrowserShim struct {
	enabled bool
}

// NewBrowserShim returns the browser-open interception behavior selected by
// url_open.browser_shim.
func NewBrowserShim(enabled bool) *BrowserShim {
	return &BrowserShim{enabled: enabled}
}

// Enabled reports whether interception is active.
func (s *BrowserShim) Enabled() bool { return s.enabled }

// LocalEnvironment installs the shim for a local pane when enabled. Even when
// disabled or degraded it clears the remote-tmux opt-in marker a local PTY
// must never inherit.
func (s *BrowserShim) LocalEnvironment() ([]string, error) {
	env := []string{"PANEMUX_SHIM_TMUX="}
	if !s.enabled {
		return env, nil
	}
	shimEnv, err := browserShimEnvForLocalSession()
	return append(env, shimEnv...), err
}

// SSHSetup is the fixed setup fragment for an ordinary SSH pane.
func (s *BrowserShim) SSHSetup() string {
	if !s.enabled {
		return ""
	}
	return remoteBrowserShimSetup()
}

// TmuxEnvironment is the fixed remote-tmux customization. It applies only to
// a session tmux creates; attaching to an existing session leaves its
// environment and shell alone.
func (s *BrowserShim) TmuxEnvironment() ports.TmuxEnvironment {
	if !s.enabled {
		return ports.TmuxEnvironment{}
	}
	return ports.TmuxEnvironment{
		Install:    remoteBrowserShimInstall(),
		Executable: `"$PANEMUX_SHIM_DIR/panemux-open"`,
		Variables: []string{
			`"BROWSER=$PANEMUX_SHIM_DIR/panemux-open"`,
			`PANEMUX_SHIM_TMUX=1`,
		},
		ShellSetup: remoteTmuxBrowserShell,
	}
}

// installLocalBrowserShim writes the shim and its aliases into the user cache
// directory and returns the directory holding them.
func installLocalBrowserShim() (string, error) {
	cacheDir, err := cachedir.Dir()
	if err != nil {
		return "", fmt.Errorf("resolving user cache directory: %w", err)
	}
	dir := filepath.Join(cacheDir, filepath.FromSlash(browserShimCacheSubdir))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating shim directory: %w", err)
	}
	primary := filepath.Join(dir, browserShimPrimaryName)
	if err := writeShimFile(primary); err != nil {
		return "", err
	}
	for _, alias := range browserShimAliases {
		if err := writeShimFile(filepath.Join(dir, alias)); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func writeShimFile(path string) error {
	// Written restrictively first, then made executable for its owner only:
	// the shim has to be runnable, but no wider than the user's own cache
	// directory it lives in (created 0700 above).
	if err := os.WriteFile(path, []byte(browserShimScript), 0o600); err != nil {
		return fmt.Errorf("writing browser shim: %w", err)
	}
	//coverage:exempt a post-write chmod failure needs a filesystem fault injection seam
	if err := os.Chmod(path, 0o700); err != nil {
		return fmt.Errorf("making browser shim executable: %w", err)
	}
	return nil
}

// localBrowserShimEnv returns the environment entries that point a local
// pane's shell at the shim, keeping the pre-panemux PATH available so the
// shim can fall through to the real opener.
func localBrowserShimEnv(dir, currentPath string) []string {
	env := []string{
		"BROWSER=" + filepath.Join(dir, browserShimPrimaryName),
		"PANEMUX_SHIM_FALLBACK_PATH=" + currentPath,
	}
	if currentPath == "" {
		return append(env, "PATH="+dir)
	}
	return append(env, "PATH="+dir+string(os.PathListSeparator)+currentPath)
}

// browserShimEnvForLocalSession installs the shim and returns the environment
// entries for a local pane. Failures are not fatal: a pane must still start
// when the cache directory is unavailable, just without interception.
func browserShimEnvForLocalSession() ([]string, error) {
	dir, err := installLocalBrowserShim()
	if err != nil {
		return nil, err
	}
	return localBrowserShimEnv(dir, os.Getenv("PATH")), nil
}

// remoteBrowserShimSetup returns the shell snippet that installs the shim on
// an SSH host and exports the pointers to it. Every step is best-effort: a
// read-only home directory must leave the pane working, just without
// interception. The script text is a fixed literal, quoted with the same
// discipline every other remote argument uses.
func remoteBrowserShimSetup() string {
	return `PANEMUX_SHIM_TMUX=; export PANEMUX_SHIM_TMUX; ` + remoteBrowserShimInstall() +
		`if [ -x "$PANEMUX_SHIM_DIR/panemux-open" ]; then ` +
		`PANEMUX_SHIM_FALLBACK_PATH="$PATH"; export PANEMUX_SHIM_FALLBACK_PATH; ` +
		`BROWSER="$PANEMUX_SHIM_DIR/panemux-open"; export BROWSER; ` +
		`PATH="$PANEMUX_SHIM_DIR:$PATH"; export PATH; fi; `
}

// remoteBrowserShimInstall writes the shared shim without exporting anything
// into a tmux client's environment: a new server must not inherit the shim as
// its global default. ssh_tmux sets only the new session's environment with -e.
func remoteBrowserShimInstall() string {
	dir := `"$HOME/.cache/` + browserShimCacheSubdir + `"`
	primary := `"$PANEMUX_SHIM_DIR/` + browserShimPrimaryName + `"`

	var b strings.Builder
	fmt.Fprintf(&b, "PANEMUX_SHIM_DIR=%s; ", dir)
	b.WriteString("{ mkdir -p \"$PANEMUX_SHIM_DIR\"")
	fmt.Fprintf(&b, " && printf '%s' > %s", printfOctalFormat(browserShimScript), primary)
	fmt.Fprintf(&b, " && chmod 700 %s", primary)
	for _, alias := range browserShimAliases {
		fmt.Fprintf(&b, " && ln -sf %s \"$PANEMUX_SHIM_DIR/%s\"", browserShimPrimaryName, alias)
	}
	b.WriteString("; } >/dev/null 2>&1; ")
	return b.String()
}

// printfOctalFormat returns a printf format that prints s exactly. Every byte
// outside a small set of plain characters is written as a three-digit octal
// escape, so the result has no newline, quote, `%`, `\` escape of its own,
// `$` or `!`: it stays one line inside single quotes, which a csh-family
// login shell requires (it expands `!` and rejects newlines even there).
func printfOctalFormat(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — octal-escaping a boundary character prints the same byte
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9',
			c == ' ', c == '_', c == '.', c == '/', c == ':', c == ',', c == '-':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "\\%03o", c)
		}
	}
	return b.String()
}

// tmux takes a new pane's PATH from its attaching client, overriding even
// new-session -e PATH. Set it inside the pane before its configured command
// runs instead. The command is operator-owned tmux configuration, handed as
// one argument to the same default shell tmux would otherwise have invoked.
const remoteTmuxBrowserShell = `PANEMUX_SHIM_FALLBACK_PATH="$PATH"; export PANEMUX_SHIM_FALLBACK_PATH; ` +
	`PATH="${BROWSER%/*}:$PATH"; export PATH; ` +
	`PANEMUX_SHIM_COMMAND=$(tmux display-message -p -t "$TMUX_PANE" '#{default-command}'); ` +
	`if [ -n "$PANEMUX_SHIM_COMMAND" ]; then ` +
	`exec "$SHELL" -c "$PANEMUX_SHIM_COMMAND"; fi; ` +
	`case "${SHELL##*/}" in bash|zsh|fish|sh|dash|ksh|csh|tcsh) exec "$SHELL" -l;; *) exec "$SHELL";; esac`
