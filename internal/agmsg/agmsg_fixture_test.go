package agmsg

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fixtureDir holds Tier 1 of the agmsg compatibility contract (see
// docs/backend/agent-board/agmsg.md#agmsg-compatibility-contract): fast,
// hermetic tests that assert panemux's own parsing against frozen, versioned
// output captured from a real agmsg install at TestedAgmsgVersion. See
// fixtureDir/README.md for how it is regenerated, and for what the capture
// caught that the hand-written fixtures it replaced could not.
const fixtureDir = "testdata/agmsg-v" + TestedAgmsgVersion

// Read expected capture metadata independently of the production parser. Bumps
// change data, never these tests; opaque IDs remain anchored to response order.
type capturedMessageMetadata struct {
	At time.Time
	ID string
}

func fixtureMessages(t *testing.T) []capturedMessageMetadata {
	t.Helper()
	var rows []capturedMessageMetadata
	for _, line := range bytes.Split(bytes.TrimSpace(readFixture(t, "get_team_messages.jsonl")), []byte("\n")) {
		var row capturedMessageMetadata
		require.NoError(t, json.Unmarshal(line, &row))
		rows = append(rows, row)
	}
	require.Len(t, rows, 4)
	return rows
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtureDir, name))
	require.NoError(t, err)
	return data
}

func TestAgmsgFixture_TeamMessages_ParsesAllRowsInOrder(t *testing.T) {
	data := readFixture(t, "get_team_messages.jsonl")

	rows := parseAgmsgMessageRows(data, "local")
	require.Len(t, rows, 4)

	assert.Equal(t, fixtureMessages(t)[0].ID, rows[0].ID)
	assert.Equal(t, "pane-a", rows[0].From)
	assert.Equal(t, "pane-b", rows[0].To)
	assert.Equal(t, "please review my latest commit", rows[0].Body)
	assert.Equal(t, "local", rows[0].Host)
	assert.Equal(t, "panemux", rows[0].Team)
	assert.Equal(t, fixtureMessages(t)[0].At, rows[0].At)

	assert.Equal(t, fixtureMessages(t)[3].ID, rows[3].ID)
	assert.Equal(t, "lgtm, merging now", rows[3].Body)
	assert.Equal(t, `{"kind":"board_status","state":"working","cwd":"/tmp/sample-project","branch":"feature/x",`+
		`"repo":"owner/repo","pr_url":"https://github.com/owner/repo/pull/123","last_tool":"Edit internal/api/handler.go",`+
		`"summary":"fixing failing tests"}`, rows[1].Body,
		"status-shaped payloads remain opaque transport bodies")
	assert.Equal(t, `{"state":"looks like status but has no kind field"}`, rows[2].Body)
}

//efficacy:exempt parser regression against a real release capture; parsing already preserved arbitrary from/to strings
func TestAgmsgFixture_QualifiedMessages(t *testing.T) {
	// This historical capture remains pinned even when the current fixture advances.
	data, err := os.ReadFile("testdata/agmsg-v1.7.1/get_qualified_messages.jsonl")
	require.NoError(t, err)
	rows := parseAgmsgMessageRows(data, "ssh:build.1")
	require.Len(t, rows, 2)
	assert.Equal(t, "orch.1@local", rows[0].From)
	assert.Equal(t, "worker.2@ssh:build.1", rows[0].To)
	assert.Equal(t, "worker.2@ssh:build.1", rows[1].From)
	assert.Equal(t, "orch.1@local", rows[1].To)
	for _, row := range rows {
		assert.Equal(t, "relay-contract", row.Team)
		assert.Equal(t, "ssh:build.1", row.Host)
		assert.Equal(t, "'quoted' $(id) `whoami`\n世界", row.Body)
		assert.NotEmpty(t, row.ID)
		assert.False(t, row.At.IsZero())
	}
}

func TestAgmsgFixture_TeamMembers_ParseNamesInOrder(t *testing.T) {
	data := readFixture(t, "get_team_members.jsonl")

	assert.Equal(t, []string{"pane-a", "pane-b"}, parseAgmsgMemberNames(data),
		"the relay's roster precheck must consume the members JSONL shape captured from real agmsg")
}

func TestAgmsgFixture_TeamMessages_FilterRowsAfterCursor(t *testing.T) {
	data := readFixture(t, "get_team_messages.jsonl")
	rows := parseAgmsgMessageRows(data, "local")

	newRows := filterRowsAfter(rows, fixtureMessages(t)[1].ID)
	require.Len(t, newRows, 2)
	assert.Equal(t, fixtureMessages(t)[2].ID, newRows[0].ID)
	assert.Equal(t, fixtureMessages(t)[3].ID, newRows[1].ID)
}

// TestAgmsgFixture_TeamMessages_IDsAreNotNumeric is the hermetic guard
// against the assumption the real capture disproved. If a future fixture
// refresh ever brings integer ids back, that is a storage-driver change
// worth noticing deliberately rather than inheriting.
func TestAgmsgFixture_TeamMessages_IDsAreNotNumeric(t *testing.T) {
	data := readFixture(t, "get_team_messages.jsonl")
	rows := parseAgmsgMessageRows(data, "local")
	require.Len(t, rows, 4)

	for _, r := range rows {
		_, err := strconv.ParseInt(r.ID, 10, 64)
		assert.Error(t, err, "agmsg %s ids are opaque text, not integers: %q", TestedAgmsgVersion, r.ID)
	}
}

// TestAgmsgFixture_TeamMessages_LexicographicOrderDiffersFromReturnedOrder
// records why the cursor anchors on position rather than on any comparison:
// these four rows were written in the same millisecond, so their UUIDv7
// prefixes are identical and only the random bits separate them.
func TestAgmsgFixture_TeamMessages_LexicographicOrderDiffersFromReturnedOrder(t *testing.T) {
	data, err := os.ReadFile("testdata/agmsg-v1.2.0/get_team_messages.jsonl")
	require.NoError(t, err)
	rows := parseAgmsgMessageRows(data, "local")
	require.Len(t, rows, 4)

	returned := make([]string, 0, len(rows))
	for _, r := range rows {
		returned = append(returned, r.ID)
	}
	sorted := append([]string(nil), returned...)
	sort.Strings(sorted)

	assert.NotEqual(t, returned, sorted,
		"sorting these ids as strings must not reproduce api.sh's own order — a fixture where it "+
			"does no longer demonstrates the hazard it was captured for")
}
