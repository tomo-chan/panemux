package agmsg_test

// Shared harness for tests that need a full board.MessageClient: reads
// through panemux's script adapter, writes through the idempotent relay
// sink, with script execution over a host.Runner. In production that runner
// is the destination agent's in-process execution; here it is whatever exec
// channel the test owns. The body travels base64-encoded inside a fixed
// wrapper because host.Runner carries no stdin.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"

	"bytes"
	"github.com/stretchr/testify/require"
	"panemux/internal/agmsg"
	"panemux/internal/host"
	"panemux/internal/relay"
	"path/filepath"
)

type harnessTransport struct {
	runner host.Runner
	root   string
}

// relayHarnessSendWrapper mirrors the shape production's write path uses:
// positional identities, body data decoded inside a fixed script and piped
// to send.sh's stdin behind --body - --force.
const relayHarnessSendWrapper = `send="$1"; team="$2"; from="$3"; to="$4"; ` +
	`body=$(printf '%s' "$5" | base64 -d) && printf '%s' "$body" | "$send" "$team" "$from" "$to" --body - --force`

// harnessExecArguments mirrors the production adapter's discipline: fixed
// script text, every value a positional parameter the runner quotes.
const harnessExecArguments = `exec "$@"`

func (t harnessTransport) Send(ctx context.Context, team, from, to, body string) error {
	encoded := base64.StdEncoding.EncodeToString([]byte(body))
	_, err := t.runner.Run(ctx, harnessExecArguments,
		"sh", "-c", relayHarnessSendWrapper, "test-send",
		t.root+"/scripts/send.sh", team, from, to, encoded)
	return err //nolint:wrapcheck // test harness
}

func harnessArgs(root, team, beforeID string, limit int) []string {
	args := []string{root + "/scripts/api.sh", "get", "teams", team, "messages", "--limit", strconv.Itoa(limit)}
	if beforeID != "" {
		args = append(args, "--before-id", beforeID)
	}
	return args
}

func (t harnessTransport) Messages(ctx context.Context, team, beforeID string, limit int) ([]relay.HistoryRow, error) {
	out, err := t.runner.Run(ctx, harnessExecArguments, harnessArgs(t.root, team, beforeID, limit)...)
	if err != nil {
		return nil, fmt.Errorf("read sink history: %w", err)
	}
	return parseHarnessRows(out), nil
}

type harnessWireRow struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Team string `json:"team"`
	From string `json:"from"`
	To   string `json:"to"`
	Body string `json:"body"`
}

func parseHarnessRows(data []byte) []relay.HistoryRow {
	var rows []relay.HistoryRow
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var raw harnessWireRow
		if err := json.Unmarshal(line, &raw); err != nil || raw.Type != "message_sent" {
			continue
		}
		rows = append(rows, relay.HistoryRow{ID: raw.ID, Team: raw.Team, From: raw.From, To: raw.To, Body: raw.Body})
	}
	return rows
}

// harnessClient composes panemux's read client with the sink the destination
// host's agent owns in production, mirroring the cmd/panemux composite.
type harnessClient struct {
	*agmsg.RemoteAgmsgClient
	sink *relay.Sink
}

func (c harnessClient) WriteMessage(ctx context.Context, write relay.Write) error {
	return c.sink.Write(ctx, write) //nolint:wrapcheck // test composite seam
}

func newHarnessClient(t *testing.T, id, root string, runner host.Runner) harnessClient {
	t.Helper()
	sink, err := relay.NewFileSink(
		filepath.Join(t.TempDir(), "relay-writes.json"), harnessTransport{runner: runner, root: root})
	require.NoError(t, err)
	return harnessClient{RemoteAgmsgClient: agmsg.NewRemoteAgmsgClient(id, root, runner), sink: sink}
}
