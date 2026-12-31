// Package agmsg adapts operator-installed agmsg scripts to the local relay
// transport and to managed install, update, and verification operations.
package agmsg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"panemux/internal/homedir"
	"panemux/internal/relay"
)

// LocalRelayTransport executes the operator-installed agmsg copy on the host
// where this process resides, adapting it to the relay.Transport port. The
// shell executable is a hardcoded system literal; team/from/to are validated
// positional parameters and the body is stdin data, never script text or an
// option-bearing argument.
//
// Both relay write-log owners use it: panemux-agent serves the write RPC
// with it, and the panemux server's in-process Sink writes its own host's
// agmsg store through the same validated invocation shape.
type LocalRelayTransport struct {
	// Home resolves the home directory the agmsg install is rooted beneath.
	// Nil uses homedir.Dir, the repository's single os.UserHomeDir seam.
	Home func() (string, error)
}

const localRelaySendScript = agmsgEnvironment +
	`exec "$HOME/.agents/skills/agmsg/scripts/send.sh" "$1" "$2" "$3" --body - --force`
const localRelayMembersScript = agmsgEnvironment +
	`exec "$HOME/.agents/skills/agmsg/scripts/api.sh" get teams "$1" members`

const localRelayMessagesScript = agmsgEnvironment + `if [ -n "$3" ]; then
  exec "$HOME/.agents/skills/agmsg/scripts/api.sh" get teams "$1" messages --limit "$2" --before-id "$3"
else
  exec "$HOME/.agents/skills/agmsg/scripts/api.sh" get teams "$1" messages --limit "$2"
fi`

func (t LocalRelayTransport) resolveHome() (string, error) {
	home := t.Home
	if home == nil {
		home = homedir.Dir
	}
	resolved, err := home()
	if err != nil {
		return "", fmt.Errorf("resolving agmsg home: %w", err)
	}
	if resolved == "" || resolved[0] != '/' {
		return "", fmt.Errorf("agmsg home must be absolute, got %q", resolved)
	}
	return resolved, nil
}

// localRelayEnv replaces HOME rather than appending a duplicate: with two
// HOME entries a shell reads the first, which is the unsubstituted process
// environment — the opposite of the substitution the seam exists for.
func localRelayEnv(home string) []string {
	//mutation:exempt[ARITHMETIC_BASE] EQUIVALENT: capacity affects allocation slack only
	env := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "HOME=") {
			continue
		}
		env = append(env, entry)
	}
	return append(env, "HOME="+home)
}

func (t LocalRelayTransport) Send(ctx context.Context, team, from, to, body string) error {
	if err := relay.ValidateIdentifier("team", team); err != nil {
		return err //nolint:wrapcheck // transparent shared validation contract
	}
	if err := relay.ValidateIdentity("from", from); err != nil {
		return err //nolint:wrapcheck // transparent shared validation contract
	}
	if err := relay.ValidateIdentity("to", to); err != nil {
		return err //nolint:wrapcheck // transparent shared validation contract
	}
	if err := relay.ValidateBody(body); err != nil {
		return err //nolint:wrapcheck // transparent shared validation contract
	}
	home, err := t.resolveHome()
	if err != nil {
		return fmt.Errorf("%w: %w", relay.ErrWriteNotStored, err)
	}
	//nolint:gosec // literal shell plus validated positional data; body stays on stdin
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", localRelaySendScript, "panemux-relay-write",
		team, from, to)
	cmd.Env = localRelayEnv(home)
	cmd.Stdin = strings.NewReader(body)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		wrapped := fmt.Errorf("agmsg send.sh (local): %w: %s", err, strings.TrimSpace(stderr.String()))
		var exitErr *exec.ExitError
		//mutation:exempt[CONDITIONALS_BOUNDARY] EQUIVALENT: Cmd.Run never returns ExitError for exit code 0 here
		if errors.As(err, &exitErr) && exitErr.ExitCode() >= 0 {
			// send.sh's contract for an ordinary non-zero exit is that its storage
			// write did not commit. A signal or cancellation is different: the
			// process can die after commit, so that outcome remains uncertain.
			return fmt.Errorf("%w: %w", relay.ErrWriteNotStored, wrapped)
		}
		return wrapped
	}
	return nil
}

// Members returns the unqualified names in one local agmsg team roster. The
// api.sh members verb emits one JSON object per line rather than an array.
func (t LocalRelayTransport) Members(ctx context.Context, team string) ([]string, error) {
	if err := relay.ValidateIdentifier("team", team); err != nil {
		return nil, err //nolint:wrapcheck // transparent shared validation contract
	}
	home, err := t.resolveHome()
	if err != nil {
		return nil, err
	}
	//nolint:gosec // literal shell plus validated positional data
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", localRelayMembersScript, "panemux-relay-members", team)
	cmd.Env = localRelayEnv(home)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("agmsg api.sh members (local): %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseLocalRelayMembers(out), nil
}

func (t LocalRelayTransport) Messages(
	ctx context.Context, team, beforeID string, limit int,
) ([]relay.HistoryRow, error) {
	if err := relay.ValidateIdentifier("team", team); err != nil {
		return nil, err //nolint:wrapcheck // transparent shared validation contract
	}
	if limit <= 0 {
		return nil, fmt.Errorf("agmsg messages limit must be positive, got %d", limit)
	}
	home, err := t.resolveHome()
	if err != nil {
		return nil, err
	}
	//nolint:gosec // literal shell plus validated positional data
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", localRelayMessagesScript, "panemux-relay-read",
		team, strconv.Itoa(limit), beforeID)
	cmd.Env = localRelayEnv(home)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("agmsg api.sh messages (local): %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseLocalRelayHistoryRows(out), nil
}

const agmsgMessageSentType = "message_sent"

type localRelayHistoryWireRow struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Team string `json:"team"`
	From string `json:"from"`
	To   string `json:"to"`
	Body string `json:"body"`
	At   string `json:"at"`
}

type localRelayMemberWireRow struct {
	Name string `json:"name"`
}

func parseLocalRelayMembers(data []byte) []string {
	var members []string
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var raw localRelayMemberWireRow
		if err := json.Unmarshal(line, &raw); err != nil || raw.Name == "" {
			continue
		}
		members = append(members, raw.Name)
	}
	return members
}

func parseLocalRelayHistoryRows(data []byte) []relay.HistoryRow {
	var rows []relay.HistoryRow
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var raw localRelayHistoryWireRow
		if err := json.Unmarshal(line, &raw); err != nil || raw.Type != agmsgMessageSentType {
			continue
		}
		at, _ := time.Parse(time.RFC3339, raw.At)
		rows = append(rows, relay.HistoryRow{At: at, ID: raw.ID, Team: raw.Team, From: raw.From, To: raw.To, Body: raw.Body})
	}
	return rows
}
