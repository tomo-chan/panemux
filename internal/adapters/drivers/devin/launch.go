package devin

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
)

// NewSession names a new Devin session. Devin picks the session's slug once
// it runs, so only its random tmux session is known at launch.
func (Driver) NewSession(r io.Reader) (string, string, error) {
	name, err := newRandomTmuxSession(r)
	return "", name, err
}

func (Driver) ValidNewSessionID(id string) bool { return id == "" }

func (Driver) ValidResumeSessionID(id string) bool { return validDevinSessionID.MatchString(id) }

func (Driver) TmuxSessionFor(id string) string { return tmuxSessionFor(id) }

func (Driver) LaunchRefusals() map[string]string { return nil }
func (Driver) ResumeRefusals() map[string]string { return nil }

func (Driver) LaunchNote() string {
	return "Devin CLI chooses its session ID once it has started its session, so the labels are recorded once devin " +
		"has started its session. If it stops at a start-up screen, open the task's pane to answer it."
}

// NewCommand is the fixed launch fragment. A devin prompt follows "--":
// devin parses an unguarded leading "-" as an option.
func (Driver) NewCommand() string {
	return `  run='cd -- "$4" || exit 1; exec "$2" -- "$1"'`
}

// ResumeCommand is the fixed resume fragment. The session ID is passed as
// "--resume=<id>": --resume takes an optional value, and Devin recognizes a
// subcommand-shaped separate value as the subcommand instead.
func (Driver) ResumeCommand() string {
	return `  resume='cd -- "$1" || exit 1; exec "$2" "--resume=$3"'`
}

// tmuxSessionFor names the tmux session a devin resume creates: "task-" and
// eight hex digits of the session ID's SHA-256. Hashing the whole slug,
// rather than taking an eight-character slice of one that can be 128
// characters long, keeps the name short, valid, and deterministic.
func tmuxSessionFor(sessionID string) string {
	sum := sha256.Sum256([]byte(sessionID))
	return "task-" + hex.EncodeToString(sum[:4])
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
