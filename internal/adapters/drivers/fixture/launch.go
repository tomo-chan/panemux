//go:build panemux_fixture_agent

package fixture

import (
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
)

// validUUID is the only session ID the fixture agent's launch and summary
// accept.
var validUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// NewSession names a new fixture agent session. The session is given an ID
// panemux mints, as the fake CLI's launch contract requires.
func (Driver) NewSession(r io.Reader) (string, string, error) {
	id, err := newSessionID(r)
	if err != nil {
		return "", "", err
	}
	return id, tmuxSessionForTask(id), nil
}

func (Driver) ValidNewSessionID(id string) bool  { return validUUID.MatchString(id) }
func (Driver) LaunchNote() string                { return "" }
func (Driver) LaunchRefusals() map[string]string { return nil }

// NewCommand is the fixture agent's fixed launch fragment. The prompt
// follows "--", so a prompt that looks like an option is still a prompt.
func (Driver) NewCommand() string {
	return `  run='cd -- "$4" || exit 1; exec "$2" "--session-id=$3" -- "$1"'`
}

// tmuxSessionForTask names the tmux session a launch creates: "task-" and
// the first eight characters of the session ID.
func tmuxSessionForTask(sessionID string) string {
	return "task-" + sessionID[:8]
}

// newSessionID mints a version 4 UUID for a new fixture session, which the
// launch pins with --session-id so the task is known before the fake CLI has
// written anything.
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
