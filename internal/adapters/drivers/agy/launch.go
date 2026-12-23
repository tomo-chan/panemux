package agy

import (
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
)

// validConversationID is the only conversation ID a resume passes to agy.
var validConversationID = regexp.MustCompile(
	`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`,
)

// NewSession names a new Antigravity CLI session. agy picks a new
// conversation's ID itself once it has been given its first instruction, so a
// new session has none at launch.
func (Driver) NewSession(r io.Reader) (string, string, error) {
	name, err := newRandomTmuxSession(r)
	return "", name, err
}

func (Driver) ValidNewSessionID(id string) bool { return id == "" }

func (Driver) ValidResumeSessionID(id string) bool { return validConversationID.MatchString(id) }

// TmuxSessionFor names the tmux session an agy resume creates: "task-" and
// the first eight characters of the conversation ID.
func (Driver) TmuxSessionFor(id string) string { return "task-" + id[:8] }

func (Driver) LaunchRefusals() map[string]string { return nil }
func (Driver) ResumeRefusals() map[string]string { return nil }

func (Driver) LaunchNote() string {
	return "Antigravity CLI chooses its conversation ID once it has started its session, so the labels are recorded " +
		"once agy has started its session. If it stops at a start-up screen, open the task's pane to answer it."
}

// NewCommand is Antigravity CLI's fixed launch fragment. The prompt is the
// value of --prompt-interactive in its equals form: even a prompt beginning
// with "-" is part of that value, never another option. No model, permission
// or mode is given, so the host's own settings decide them.
func (Driver) NewCommand() string {
	return `  run='cd -- "$4" || exit 1; exec "$2" "--prompt-interactive=$1"'`
}

// ResumeCommand is Antigravity CLI's fixed resume fragment. --resume is the
// root help's alias of --conversation; the equals form keeps the validated ID
// inside the option's value.
func (Driver) ResumeCommand() string {
	return `  resume='cd -- "$1" || exit 1; exec "$2" "--resume=$3"'`
}

// newRandomTmuxSession names the tmux session of a task whose agent picks
// its conversation ID itself: "task-" and eight random hex digits.
func newRandomTmuxSession(r io.Reader) (string, error) {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", fmt.Errorf("generate tmux session name: %w", err)
	}
	return "task-" + hex.EncodeToString(b[:]), nil
}
