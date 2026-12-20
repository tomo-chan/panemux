package codex

import (
	"encoding/hex"
	"fmt"
	"io"
)

const (
	codexTooOldRefusal = "codex-too-old"
	codexTooOldMessage = "codex on the host is too old: it has no --no-daemon option"
)

// NewSession names a new Codex session. Codex picks a new session's ID
// itself, once it has been given its first instruction, so a new session has
// none at launch.
func (Driver) NewSession(r io.Reader) (string, string, error) {
	name, err := newRandomTmuxSession(r)
	return "", name, err
}

func (Driver) ValidNewSessionID(id string) bool { return id == "" }

// ValidResumeSessionID refuses a session name: `codex resume` takes one too,
// and only a listed UUID is passed.
func (Driver) ValidResumeSessionID(id string) bool { return validUUID.MatchString(id) }
func (Driver) TmuxSessionFor(id string) string     { return tmuxSessionForCodex(id) }

func (Driver) LaunchNote() string {
	return "Codex chooses its session ID once it has started its session, so the labels are recorded once codex " +
		"has started its session. If it stops at a start-up screen, open the task's pane to answer it."
}

func (Driver) LaunchRefusals() map[string]string {
	return map[string]string{codexTooOldRefusal: codexTooOldMessage}
}

func (Driver) ResumeRefusals() map[string]string {
	return map[string]string{codexTooOldRefusal: codexTooOldMessage}
}

// codexPrelude refuses a codex whose help lists no --no-daemon, and sets
// codex: how the fixed `sh -c` runs it, with its own directory last on PATH,
// without the shared daemon and without the update prompt (see the task
// core's launch script).
const codexPrelude = `  PATH=$PATH:${bin%/*} "$bin" --help </dev/null 2>/dev/null | grep -q -e '--no-daemon' ||
    { say 'error codex-too-old'; exit 0; }
  codex='PATH=$PATH:${2%/*}; export PATH; exec "$2" --no-daemon -c check_for_update_on_startup=false'
`

// NewCommand is Codex's fixed launch fragment. The prompt follows "--":
// codex parses an unguarded leading "-" as an option.
func (Driver) NewCommand() string {
	return codexPrelude + `  run='cd -- "$4" || exit 1; '"$codex"' -- "$1"'`
}

// ResumeCommand is Codex's fixed resume fragment. Its session ID follows
// "--": `codex resume <id> '-h …'` prints its help and exits 0.
func (Driver) ResumeCommand() string {
	return codexPrelude + `  resume='cd -- "$1" || exit 1; '"$codex"' resume -- "$3"'`
}

// tmuxSessionForCodex names the tmux session a codex resume creates: "task-"
// and the last eight characters of the session ID. Codex's IDs are version 7
// UUIDs, which begin with their creation time, so two sessions started within
// a minute share their first eight characters; the last eight are random.
func tmuxSessionForCodex(sessionID string) string {
	return "task-" + sessionID[len(sessionID)-8:]
}

// newRandomTmuxSession names the tmux session of a task whose agent picks
// its session ID itself: "task-" and eight random hex digits.
func newRandomTmuxSession(r io.Reader) (string, error) {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", fmt.Errorf("generate tmux session name: %w", err)
	}
	return "task-" + hex.EncodeToString(b[:]), nil
}
