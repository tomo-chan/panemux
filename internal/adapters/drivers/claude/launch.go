package claude

import (
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
)

// validUUID is the only session ID a launch or resume passes to claude.
var validUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// NewSession names a new Claude Code session. A new session is given a
// session ID panemux mints, so the task and its labels are known before
// claude has written anything.
func (Driver) NewSession(r io.Reader) (string, string, error) {
	id, err := newSessionID(r)
	if err != nil {
		return "", "", err
	}
	return id, tmuxSessionForTask(id), nil
}

func (Driver) ValidNewSessionID(id string) bool    { return validUUID.MatchString(id) }
func (Driver) ValidResumeSessionID(id string) bool { return validUUID.MatchString(id) }
func (Driver) TmuxSessionFor(id string) string     { return tmuxSessionForTask(id) }
func (Driver) LaunchRefusals() map[string]string   { return nil }
func (Driver) ResumeRefusals() map[string]string   { return nil }
func (Driver) LaunchNote() string                  { return "" }

// NewCommand is Claude Code's fixed launch fragment. The prompt follows
// "--", so a prompt that looks like an option is still a prompt.
func (Driver) NewCommand() string {
	return `  run='cd -- "$4" || exit 1; exec "$2" "--session-id=$3" -- "$1"'`
}

// ResumeCommand passes the session ID as "--resume=<id>": `--resume` takes
// an optional value, and an ID given as a separate argument that began with
// "-" would be parsed as an option.
func (Driver) ResumeCommand() string {
	return `  resume='cd -- "$1" || exit 1; exec "$2" "--resume=$3"'`
}

// tmuxSessionForTask names the tmux session a launch or resume creates:
// "task-" and the first eight characters of the session ID. A resumed task
// gets the same name its launch did.
func tmuxSessionForTask(sessionID string) string {
	return "task-" + sessionID[:8]
}

// newSessionID mints a version 4 UUID for a new claude session, which the
// launch pins with --session-id so the task — and its labels — are known
// before claude has written anything.
func newSessionID(r io.Reader) (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", fmt.Errorf("generate session id: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}
