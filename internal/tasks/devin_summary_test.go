package tasks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/fileops"
	"panemux/internal/homedir"
)

const devinSummaryTestSession = "persistent-boursin"

func devinMessage(role string, content any, extra map[string]any) string {
	message := map[string]any{"role": role, "content": content}
	for key, value := range extra {
		message[key] = value
	}
	raw, err := json.Marshal(message)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func devinUserMessage(id, text string) string {
	return devinMessage("user", text, map[string]any{
		"message_id": id,
		"metadata":   map[string]any{"is_user_input": true},
	})
}

func devinAssistantMessage(id, text string) string {
	return devinMessage("assistant", []any{map[string]any{"type": "text", "text": text}},
		map[string]any{"message_id": id})
}

func devinTranscript(text string) []byte {
	body := devinUserMessage("u", text) + "\n"
	return transcriptOutput(len(body), body)
}

func devinSQLQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// devinSummaryTestSessionRow and devinSummaryTestNode are the small parts of
// Devin CLI's sessions.db the summary reader uses. mainChainID is nil for a
// legacy row whose main_chain_id is NULL.
type devinSummaryTestSessionRow struct {
	id          string
	mainChainID string
	hidden      int
}

type devinSummaryTestNode struct {
	session   string
	json      string
	metadata  string
	node      int
	parent    int
	createdAt int64
}

func devinSummaryMainChain(id int) string { return strconv.Itoa(id) }

func writeDevinSummaryDB(
	t *testing.T, home string, sessions []devinSummaryTestSessionRow, nodes []devinSummaryTestNode,
) {
	t.Helper()
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		t.Skip("sqlite3 is not on PATH")
	}
	dir := filepath.Join(home, ".local", "share", "devin", "cli")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	db := filepath.Join(dir, "sessions.db")

	var sql strings.Builder
	sql.WriteString("CREATE TABLE sessions (" +
		"id TEXT PRIMARY KEY, hidden INTEGER NOT NULL DEFAULT 0, main_chain_id INTEGER);")
	sql.WriteString("CREATE TABLE message_nodes (" +
		"row_id INTEGER PRIMARY KEY, session_id TEXT, node_id INTEGER, parent_node_id INTEGER, " +
		"chat_message TEXT, created_at INTEGER, metadata TEXT);")
	for _, session := range sessions {
		mainChain := session.mainChainID
		if mainChain == "" {
			mainChain = "NULL"
		}
		fmt.Fprintf(&sql, "INSERT INTO sessions(id, hidden, main_chain_id) VALUES (%s, %d, %s);",
			devinSQLQuote(session.id), session.hidden, mainChain)
	}
	for _, node := range nodes {
		metadata := node.metadata
		if metadata == "" {
			metadata = "{}"
		}
		fmt.Fprintf(&sql,
			"INSERT INTO message_nodes(session_id, node_id, parent_node_id, chat_message, created_at, metadata) "+
				"VALUES (%s, %d, %d, %s, %d, %s);",
			devinSQLQuote(node.session), node.node, node.parent, devinSQLQuote(node.json), node.createdAt,
			devinSQLQuote(metadata))
	}
	out, err := exec.Command(sqlite, db, sql.String()).CombinedOutput() //nolint:gosec // this test's own database
	require.NoError(t, err, string(out))
}

// createDevinSummaryDB makes the small part of Devin CLI's sessions.db the
// summary reader uses. The assistant row is pretty-printed with real
// newlines, which the shell query must flatten back into one JSON object per
// output row.
func createDevinSummaryDB(t *testing.T, home string) {
	t.Helper()
	user := devinUserMessage("u1", "Fix the flaky test")
	assistant := devinMessage("assistant", []any{
		map[string]any{"type": "text", "text": "I found the race."},
		map[string]any{"type": "tool_use", "name": "Bash", "input": map[string]string{"command": "cat .env"}},
	}, map[string]any{
		"message_id": "a1",
		"tool_calls": []any{map[string]any{"name": "secret-tool-call"}},
		"thinking":   "secret-thinking",
	})
	assistant = strings.ReplaceAll(assistant, ",", ",\n")
	notInput := devinMessage("user", "secret-not-user-input", map[string]any{
		"message_id": "u2", "metadata": map[string]any{"is_user_input": false},
	})
	tool := devinMessage("tool", "secret-tool", nil)
	system := devinMessage("system", "secret-system", nil)
	otherSession := devinUserMessage("other", "secret-other-session")
	hiddenSession := devinUserMessage("hidden", "secret-hidden-session")

	writeDevinSummaryDB(t, home,
		[]devinSummaryTestSessionRow{
			{id: devinSummaryTestSession, mainChainID: devinSummaryMainChain(6)},
			{id: "other-session"},
			{id: "hidden-session", hidden: 1},
		},
		[]devinSummaryTestNode{
			{session: devinSummaryTestSession, json: assistant, node: 2, parent: 1, createdAt: 100},
			{session: devinSummaryTestSession, json: user, node: 1, parent: 0, createdAt: 100},
			{session: devinSummaryTestSession, json: notInput, node: 3, parent: 2, createdAt: 100},
			{session: devinSummaryTestSession, json: tool, node: 4, parent: 3, createdAt: 100},
			{session: devinSummaryTestSession, json: system, node: 5, parent: 4, createdAt: 100},
			{session: devinSummaryTestSession, json: "{not-json", node: 6, parent: 5, createdAt: 100},
			{session: "other-session", json: otherSession, node: 1, parent: 0, createdAt: 100},
			{session: "hidden-session", json: hiddenSession, node: 1, parent: 0, createdAt: 100},
		})
}

func readDevinSummaryOutput(ctx context.Context, t *testing.T, sessionID string) []byte {
	t.Helper()
	source := devinSummarySource{}
	script, err := source.logScript(sessionID, LogVersion{})
	require.NoError(t, err)
	out, err := runLocal(ctx, script)
	require.NoError(t, err)
	return out
}

func devinSummaryMessagesFromOutput(t *testing.T, out []byte) []string {
	t.Helper()
	data, err := parseTranscriptOutput(out)
	require.NoError(t, err)

	var texts []string
	for _, row := range bytes.Split(bytes.TrimSuffix(data.Head, []byte("\n")), []byte("\n")) {
		if len(row) == 0 {
			continue
		}
		var line devinLogLine
		require.NoError(t, json.Unmarshal(row, &line), "every output row is one JSON object")
		texts = append(texts, strings.TrimSpace(messageText(line.Content)))
	}
	return texts
}

func readDevinSummaryMessages(ctx context.Context, t *testing.T, sessionID string) []string {
	t.Helper()
	return devinSummaryMessagesFromOutput(t, readDevinSummaryOutput(ctx, t, sessionID))
}

func writeDevinChainSummaryDB(t *testing.T, home, mainChainID string, nodes []devinSummaryTestNode) {
	t.Helper()
	writeDevinSummaryDB(t, home,
		[]devinSummaryTestSessionRow{{id: devinSummaryTestSession, mainChainID: mainChainID}}, nodes)
}

func assertDevinChainMessages(
	t *testing.T, mainChainID string, nodes []devinSummaryTestNode, want []string,
) {
	t.Helper()
	home := t.TempDir()
	homedir.SetForTest(t, home)
	writeDevinChainSummaryDB(t, home, mainChainID, nodes)
	assert.Equal(t, want, readDevinSummaryMessages(context.Background(), t, devinSummaryTestSession))
}

func TestDevinSummarySource_ValidSessionID(t *testing.T) {
	source := devinSummarySource{}
	for _, id := range []string{devinSummaryTestSession, "abc123", "ABC_123-x", strings.Repeat("a", 128)} {
		assert.True(t, source.validSessionID(id), id)
	}
	for _, id := range []string{
		"", "-leading", "_leading", "bad id", "bad;id", "bad/id", ".hidden", "a'b", "$(x)", "a\nb", strings.Repeat("a", 129),
	} {
		assert.False(t, source.validSessionID(id), id)
	}
}

func TestDevinSummarySource_LogScriptValidationAndShape(t *testing.T) {
	source := devinSummarySource{}
	script, err := source.logScript(devinSummaryTestSession, LogVersion{})
	require.NoError(t, err)
	assert.Contains(t, script, "sid='"+devinSummaryTestSession+"'")
	assert.Contains(t, script, `db="$HOME/.local/share/devin/cli/sessions.db"`)
	assert.Contains(t, script, `sqlite3 -readonly "$db"`)
	assert.Contains(t, script, `tmp=$(mktemp "${TMPDIR:-/tmp}/panemux-devin-transcript.XXXXXX") || exit 1`)
	assert.Contains(t, script, `trap 'rm -f "$tmp"' EXIT`)
	assert.Contains(t, script, `WITH RECURSIVE`)
	assert.Contains(t, script, `s.main_chain_id IS NULL`, "a legacy NULL main chain falls back to node order")
	assert.Contains(t, script, `c.depth < 100000`, "corrupt parent cycles are bounded")
	assert.Contains(t, script, `json_extract(c.metadata, '$.summarized_from')`, "compaction lineage is followed")
	assert.Contains(t, script, `json_valid(c.metadata)`, "malformed node metadata must not error the whole query")
	assert.Contains(t, script, `ORDER BY`)
	assert.Contains(t, script, `json_extract(chat_message, '$.metadata.is_user_input') = 1`)
	assert.Contains(t, script, `CASE WHEN json_valid(chat_message) THEN`, "invalid JSON must not error the whole query")
	assert.Contains(t, script, `replace(replace(chat_message, char(10), ' '), char(13), ' ')`)
	assert.Contains(t, script, "::panemux-transcript v1")
	assert.NotContains(t, script, "{{")

	for _, id := range []string{"", "bad;id", "a'b", "a b", "../x", "$(x)", "a\nb", strings.Repeat("a", 129)} {
		script, err := source.logScript(id, LogVersion{})
		assert.ErrorIs(t, err, ErrInvalidSummary, id)
		assert.EqualError(t, err, "invalid task summary request: invalid devin session ID")
		assert.Empty(t, script, "an invalid ID never reaches a script")
	}
	assert.Empty(t, source.version())
}

// The fixed script reads the visible session's user-input and assistant rows
// from the real SQLite database along its main chain, and frames them exactly
// as parseTranscriptOutput expects. Rows outside that selection never leave
// the host, and the temporary transcript is removed.
func TestRunLocal_DevinSummaryLogScriptReadsTheSessionDatabase(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	tmpRoot := t.TempDir()
	t.Setenv("TMPDIR", tmpRoot)
	createDevinSummaryDB(t, home)

	source := devinSummarySource{}
	script, err := source.logScript(devinSummaryTestSession, LogVersion{})
	require.NoError(t, err)
	out, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	data, err := parseTranscriptOutput(out)
	require.NoError(t, err)
	assert.True(t, data.Whole)

	rows := bytes.Split(bytes.TrimSuffix(data.Head, []byte("\n")), []byte("\n"))
	require.Len(t, rows, 2)
	var messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	for _, row := range rows {
		require.True(t, json.Valid(row), "every output row is one JSON object: %q", row)
		var message struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		require.NoError(t, json.Unmarshal(row, &message))
		messages = append(messages, message)
	}
	assert.Equal(t, "user", messages[0].Role, "main-chain order, not insertion order")
	assert.Equal(t, "assistant", messages[1].Role)

	excerpt, ok, err := source.excerpt(out, devinSummaryTestSession)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Contains(t, excerpt, "[user] Fix the flaky test")
	assert.Contains(t, excerpt, "[assistant] I found the race.")
	for _, hidden := range []string{
		"secret-not-user-input", "secret-tool", "secret-system", "secret-thinking", "secret-tool-call",
		"cat .env", "secret-other-session", "secret-hidden-session",
	} {
		assert.NotContains(t, excerpt, hidden)
	}
	entries, err := os.ReadDir(tmpRoot)
	require.NoError(t, err)
	assert.Empty(t, entries, "the transcript temp file is removed")
}

// The main chain is the conversation: a sibling branch left behind by a
// fork or revert is neither summarized nor allowed to leak into the excerpt.
func TestRunLocal_DevinSummaryExcludesForkSiblingBranches(t *testing.T) {
	assertDevinChainMessages(t, devinSummaryMainChain(7), []devinSummaryTestNode{
		{session: devinSummaryTestSession, json: devinUserMessage("u1", "root request"), node: 10, parent: 0},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a1", "main answer"), node: 5, parent: 10},
		{session: devinSummaryTestSession, json: devinUserMessage("u2", "main follow-up"), node: 7, parent: 5},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a2", "fork sibling secret"), node: 6, parent: 5},
	}, []string{"root request", "main answer", "main follow-up"})
}

// A subagent head can live in message_nodes under the same session ID without
// being reachable from the main chain head. It is not part of the session's
// main conversation.
func TestRunLocal_DevinSummaryExcludesUnreachableSubagentChains(t *testing.T) {
	assertDevinChainMessages(t, devinSummaryMainChain(2), []devinSummaryTestNode{
		{session: devinSummaryTestSession, json: devinUserMessage("u1", "main request"), node: 1, parent: 0},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a1", "main answer"), node: 2, parent: 1},
		{session: devinSummaryTestSession, json: devinUserMessage("u10", "subagent request secret"), node: 10, parent: 0},
		{
			session: devinSummaryTestSession, json: devinAssistantMessage("a10", "subagent answer secret"),
			node: 11, parent: 10,
		},
	}, []string{"main request", "main answer"})
}

func TestRunLocal_DevinSummaryFollowsSummarizedFromAcrossCompaction(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	compaction := devinMessage("system", "compaction system secret", nil)
	writeDevinChainSummaryDB(t, home, devinSummaryMainChain(4), []devinSummaryTestNode{
		{session: devinSummaryTestSession, json: devinUserMessage("u1", "original instruction"), node: 1, parent: 0},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a1", "pre-compaction answer"), node: 2, parent: 1},
		{
			session: devinSummaryTestSession, json: compaction, node: 3, parent: 0,
			metadata: fmt.Sprintf(`{"summarized_from":%d}`, 2),
		},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a2", "post-compaction answer"), node: 4, parent: 3},
	})

	out := readDevinSummaryOutput(context.Background(), t, devinSummaryTestSession)
	assert.Equal(t, []string{"original instruction", "pre-compaction answer", "post-compaction answer"},
		devinSummaryMessagesFromOutput(t, out))

	excerpt, ok, err := devinSummarySource{}.excerpt(out, devinSummaryTestSession)
	require.NoError(t, err)
	require.True(t, ok)
	firstUser := strings.Index(excerpt, "[user] original instruction")
	firstAssistant := strings.Index(excerpt, "[assistant] pre-compaction answer")
	require.NotEqual(t, -1, firstUser, "the pre-compaction instruction is the excerpt's first instruction")
	require.NotEqual(t, -1, firstAssistant)
	assert.Less(t, firstUser, firstAssistant)
	assert.Contains(t, excerpt, "[assistant] post-compaction answer")
	assert.NotContains(t, excerpt, "compaction system secret")
}

func TestRunLocal_DevinSummaryOrdersMultiLevelCompactionChains(t *testing.T) {
	compaction1 := devinMessage("system", "first compaction secret", nil)
	compaction2 := devinMessage("system", "second compaction secret", nil)
	assertDevinChainMessages(t, devinSummaryMainChain(6), []devinSummaryTestNode{
		{session: devinSummaryTestSession, json: devinUserMessage("u1", "oldest instruction"), node: 1, parent: 0},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a1", "oldest answer"), node: 2, parent: 1},
		{
			session: devinSummaryTestSession, json: compaction1, node: 3, parent: 0,
			metadata: fmt.Sprintf(`{"summarized_from":%d}`, 2),
		},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a2", "middle answer"), node: 4, parent: 3},
		{
			session: devinSummaryTestSession, json: compaction2, node: 5, parent: 0,
			metadata: fmt.Sprintf(`{"summarized_from":%d}`, 4),
		},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a3", "newest answer"), node: 6, parent: 5},
	}, []string{"oldest instruction", "oldest answer", "middle answer", "newest answer"})
}

func TestRunLocal_DevinSummaryCompactionStillExcludesSiblingAndSubagentChains(t *testing.T) {
	compaction := devinMessage("system", "compaction system secret", nil)
	assertDevinChainMessages(t, devinSummaryMainChain(4), []devinSummaryTestNode{
		{session: devinSummaryTestSession, json: devinUserMessage("u1", "main instruction"), node: 1, parent: 0},
		{
			session: devinSummaryTestSession, json: devinAssistantMessage("a1", "main pre-compaction answer"),
			node: 2, parent: 1,
		},
		{
			session: devinSummaryTestSession, json: compaction, node: 3, parent: 0,
			metadata: fmt.Sprintf(`{"summarized_from":%d}`, 2),
		},
		{
			session: devinSummaryTestSession, json: devinAssistantMessage("a2", "main post-compaction answer"),
			node: 4, parent: 3,
		},
		{session: devinSummaryTestSession, json: devinUserMessage("u2", "fork sibling secret"), node: 5, parent: 1},
		{
			session: devinSummaryTestSession, json: devinAssistantMessage("a3", "fork sibling answer secret"),
			node: 6, parent: 5,
		},
		{session: devinSummaryTestSession, json: devinUserMessage("u10", "subagent request secret"), node: 10, parent: 0},
		{
			session: devinSummaryTestSession, json: devinAssistantMessage("a10", "subagent answer secret"),
			node: 11, parent: 10,
		},
	}, []string{"main instruction", "main pre-compaction answer", "main post-compaction answer"})
}

func TestRunLocal_DevinSummarySummarizedFromCycleTerminates(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	writeDevinChainSummaryDB(t, home, devinSummaryMainChain(3), []devinSummaryTestNode{
		{
			session: devinSummaryTestSession, json: devinMessage("system", "cycle compaction one", nil), node: 1, parent: 0,
			metadata: fmt.Sprintf(`{"summarized_from":%d}`, 2),
		},
		{
			session: devinSummaryTestSession, json: devinMessage("system", "cycle compaction two", nil), node: 2, parent: 0,
			metadata: fmt.Sprintf(`{"summarized_from":%d}`, 1),
		},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a1", "cycle answer"), node: 3, parent: 2},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	assert.Equal(t, []string{"cycle answer"}, readDevinSummaryMessages(ctx, t, devinSummaryTestSession))
}

func TestRunLocal_DevinSummaryDeduplicatesNodesReachedByBothLineageEdges(t *testing.T) {
	compaction := devinMessage("system", "duplicate compaction secret", nil)
	assertDevinChainMessages(t, devinSummaryMainChain(4), []devinSummaryTestNode{
		{session: devinSummaryTestSession, json: devinUserMessage("u1", "duplicate-root instruction"), node: 1, parent: 0},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a1", "duplicate answer"), node: 2, parent: 1},
		{
			session: devinSummaryTestSession, json: compaction, node: 3, parent: 2,
			metadata: fmt.Sprintf(`{"summarized_from":%d}`, 2),
		},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a2", "post-compaction answer"), node: 4, parent: 3},
	}, []string{"duplicate-root instruction", "duplicate answer", "post-compaction answer"})
}

func TestRunLocal_DevinSummaryMalformedNodeMetadataDoesNotFail(t *testing.T) {
	compaction := devinMessage("system", "compaction system secret", nil)
	assertDevinChainMessages(t, devinSummaryMainChain(4), []devinSummaryTestNode{
		{
			session: devinSummaryTestSession, json: devinUserMessage("u1", "metadata survival instruction"),
			node: 1, parent: 0, metadata: "{not-json",
		},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a1", "metadata survival answer"), node: 2, parent: 1},
		{
			session: devinSummaryTestSession, json: compaction, node: 3, parent: 0,
			metadata: fmt.Sprintf(`{"summarized_from":%d}`, 2),
		},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a2", "post-compaction answer"), node: 4, parent: 3},
	}, []string{"metadata survival instruction", "metadata survival answer", "post-compaction answer"})
}

// Reverting to an earlier main-chain head makes later node IDs unreachable:
// node_id is insertion order, not conversation membership.
func TestRunLocal_DevinSummaryStopsAtAnEarlierMainChainHead(t *testing.T) {
	assertDevinChainMessages(t, devinSummaryMainChain(2), []devinSummaryTestNode{
		{session: devinSummaryTestSession, json: devinUserMessage("u1", "kept request"), node: 1, parent: 0},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a1", "kept answer"), node: 2, parent: 1},
		{session: devinSummaryTestSession, json: devinUserMessage("u2", "reverted request secret"), node: 3, parent: 2},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a2", "reverted answer secret"), node: 4, parent: 3},
	}, []string{"kept request", "kept answer"})
}

// A corrupt parent cycle is neither followed forever nor repeated into the
// transcript, and rows outside the reachable chain still stay out.
func TestRunLocal_DevinSummaryCyclicParentChainTerminates(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	writeDevinChainSummaryDB(t, home, devinSummaryMainChain(2), []devinSummaryTestNode{
		{session: devinSummaryTestSession, json: devinUserMessage("u1", "cycle request"), node: 1, parent: 2},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a1", "cycle answer"), node: 2, parent: 1},
		{session: devinSummaryTestSession, json: devinUserMessage("u2", "outside cycle secret"), node: 3, parent: 0},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	assert.Equal(t, []string{"cycle request", "cycle answer"},
		readDevinSummaryMessages(ctx, t, devinSummaryTestSession))
}

// Legacy rows have no main_chain_id. They keep the original node_id order,
// including every valid branch row of the session.
func TestRunLocal_DevinSummaryNullMainChainFallsBackToNodeOrder(t *testing.T) {
	assertDevinChainMessages(t, "", []devinSummaryTestNode{
		{session: devinSummaryTestSession, json: devinAssistantMessage("a1", "node two"), node: 2, parent: 1},
		{session: devinSummaryTestSession, json: devinUserMessage("u1", "node one"), node: 1, parent: 0},
		{session: devinSummaryTestSession, json: devinAssistantMessage("a2", "node three sibling"), node: 3, parent: 1},
	}, []string{"node one", "node two", "node three sibling"})
}

func TestRunLocal_DevinSummaryLogScriptReportsNoTranscript(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	source := devinSummarySource{}

	script, err := source.logScript(devinSummaryTestSession, LogVersion{})
	require.NoError(t, err)
	out, err := runLocal(context.Background(), script)
	require.NoError(t, err)
	_, err = parseTranscriptOutput(out)
	assert.ErrorIs(t, err, ErrNoTranscript, "no sessions.db")

	createDevinSummaryDB(t, home)
	for _, id := range []string{"missing-session", "hidden-session"} {
		t.Run(id, func(t *testing.T) {
			script, err := source.logScript(id, LogVersion{})
			require.NoError(t, err)
			out, err := runLocal(context.Background(), script)
			require.NoError(t, err)
			_, err = parseTranscriptOutput(out)
			assert.ErrorIs(t, err, ErrNoTranscript)
			_, ok, err := source.excerpt(out, id)
			assert.False(t, ok)
			require.EqualError(t, err, "devin conversation log could not be read")
		})
	}
}

// Devin's parser keeps user and assistant text only: content as a string or
// text blocks. Tool calls and results, thinking, attachments, other roles and
// malformed lines never enter the excerpt.
func TestDevinSummarySource_ExcerptKeepsOnlyConversationText(t *testing.T) {
	user := devinUserMessage("u1", "Fix the race")
	assistant := devinMessage("assistant", []any{
		map[string]any{"type": "thinking", "text": "secret-thinking-block"},
		map[string]any{"type": "text", "text": "I found the race."},
		map[string]any{"type": "tool_use", "name": "Bash", "input": map[string]string{"command": "cat .env"}},
		map[string]any{"type": "image", "source": "secret-image"},
	}, map[string]any{
		"message_id": "a1",
		"tool_calls": []any{map[string]any{"arguments": "secret-tool-call"}},
		"thinking":   "secret-thinking",
	})
	blocks := devinMessage("user", []any{
		map[string]any{"type": "text", "text": "first part"},
		map[string]any{"type": "tool_result", "content": "secret-tool-result"},
		map[string]any{"type": "text", "text": "second part"},
	}, map[string]any{"message_id": "u2", "metadata": map[string]any{"is_user_input": true}})
	body := lines(
		user,
		`{"role":"system","content":"secret-system"}`,
		`{"role":"tool","content":"secret-tool"}`,
		assistant,
		blocks,
		`{"role":"user","content":[{"type":"tool_result","content":"secret-result"}]}`,
		"not json",
	)
	out := transcriptOutput(len(body), string(body))

	excerpt, ok, err := devinSummarySource{}.excerpt(out, devinSummaryTestSession)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Contains(t, excerpt, "[user] Fix the race")
	assert.Contains(t, excerpt, "[assistant] I found the race.")
	assert.Contains(t, excerpt, "first part\nsecond part")
	for _, hidden := range []string{
		"secret-thinking-block", "secret-thinking", "secret-tool-call", "cat .env", "secret-image",
		"secret-system", "secret-tool", "secret-tool-result", "secret-result",
	} {
		assert.NotContains(t, excerpt, hidden)
	}
}

func TestDevinSummarySource_ExcerptDeduplicatesMessageIDs(t *testing.T) {
	repeatedUser := devinUserMessage("u1", "Repeated request")
	sameReply := devinAssistantMessage("a1", "Same reply")
	idlessReply := devinMessage("assistant", "IDless reply", nil)
	body := lines(
		repeatedUser,
		repeatedUser,
		devinUserMessage("u2", "Repeated request"),
		sameReply,
		sameReply,
		idlessReply,
		idlessReply,
	)
	excerpt, ok, err := devinSummarySource{}.excerpt(transcriptOutput(len(body), string(body)), devinSummaryTestSession)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, 2, strings.Count(excerpt, "Repeated request"), "distinct message IDs are distinct conversation")
	assert.Equal(t, 1, strings.Count(excerpt, "Same reply"))
	assert.Equal(t, 2, strings.Count(excerpt, "IDless reply"), "messages without IDs are never deduplicated")

	emptyFirst := devinMessage("assistant", " ", map[string]any{"message_id": "replayed"})
	actual := devinAssistantMessage("replayed", "Actual answer")
	body = lines(emptyFirst, actual, actual)
	excerpt, ok, err = devinSummarySource{}.excerpt(transcriptOutput(len(body), string(body)), devinSummaryTestSession)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, 1, strings.Count(excerpt, "Actual answer"), "an empty replay does not consume the ID")

	emptyID := devinMessage("assistant", "Empty ID reply", map[string]any{"message_id": ""})
	numericID := devinMessage("assistant", "Numeric ID reply", map[string]any{"message_id": 1})
	stringID := devinMessage("assistant", "String ID reply", map[string]any{"message_id": "1"})
	body = lines(emptyID, emptyID, numericID, stringID)
	excerpt, ok, err = devinSummarySource{}.excerpt(transcriptOutput(len(body), string(body)), devinSummaryTestSession)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, 2, strings.Count(excerpt, "Empty ID reply"), "empty IDs are not identities")
	assert.Equal(t, 1, strings.Count(excerpt, "Numeric ID reply"))
	assert.Equal(t, 1, strings.Count(excerpt, "String ID reply"), "numeric and string IDs are different IDs")
}

// As with the other byte-framed logs, a line cut by the head or tail limit is
// dropped; the first instruction and recent messages retain their UTF-8
// boundaries and budgets.
func TestBuildDevinExcerpt_BoundsAndPartialLines(t *testing.T) {
	first := devinUserMessage("first", strings.Repeat("初", excerptFirstBytes))
	var tail []string
	for i := 0; i < 30; i++ {
		tail = append(tail, devinAssistantMessage(strconv.Itoa(i), strings.Repeat("最", excerptMessageBytes)))
	}
	tail = append(tail, devinUserMessage("last", "Newest instruction"))
	got, ok := buildDevinExcerpt(transcriptData{
		Head: append(lines(first), []byte(devinUserMessage("cut-head", "CUT-HEAD"))...),
		Tail: append([]byte(devinAssistantMessage("cut-tail", "CUT-TAIL")+"\n"), lines(tail...)...),
	})
	require.True(t, ok)
	assert.Contains(t, got, excerptFirstHeading)
	assert.Contains(t, got, "Newest instruction")
	assert.NotContains(t, got, "CUT-")
	assert.True(t, utf8.ValidString(got))
	assert.LessOrEqual(t, len(got), excerptFirstBytes+excerptRecentBytes+200)
}

func TestDevinSummarySource_ExcerptEmptyOrUnreadableLog(t *testing.T) {
	source := devinSummarySource{}
	for name, body := range map[string][]byte{
		"empty":      nil,
		"not json":   lines("hello", "world"),
		"other role": lines(`{"role":"system","content":"hi"}`),
		"blank text": lines(devinUserMessage("blank", " \n\t")),
		"wrong type": lines(devinMessage("user", 42, nil)),
	} {
		t.Run(name, func(t *testing.T) {
			excerpt, ok, err := source.excerpt(transcriptOutput(len(body), string(body)), devinSummaryTestSession)
			require.NoError(t, err)
			assert.False(t, ok)
			assert.Empty(t, excerpt)
		})
	}
	for name, out := range map[string][]byte{
		"garbled": []byte("garbled"),
		"none":    []byte("::panemux-transcript none\n"),
	} {
		t.Run(name, func(t *testing.T) {
			excerpt, ok, err := source.excerpt(out, devinSummaryTestSession)
			require.EqualError(t, err, "devin conversation log could not be read")
			assert.False(t, ok)
			assert.Empty(t, excerpt)
		})
	}
}

// fakeDevin installs a devin stand-in on PATH. It records its argv, working
// directory, modes, prompt file and stdin before running action.
func fakeDevin(t *testing.T, action string) (record, promptCopy string) {
	t.Helper()
	dir := t.TempDir()
	record = filepath.Join(dir, "record")
	promptCopy = filepath.Join(dir, "prompt-copy")
	script := `#!/bin/sh
{
	pwd
	for a in "$@"; do printf 'ARG:%s\n' "$a"; done
	prompt=
	while [ $# -gt 0 ]; do
		case "$1" in
		--prompt-file) shift; prompt=$1 ;;
		esac
		shift
	done
	printf 'PROMPT_FILE:%s\n' "$prompt"
	if [ -n "$prompt" ]; then
		if stat -c %a . >/dev/null 2>&1; then
			stat -c 'CWD_MODE:%a' .
			stat -c 'PROMPT_MODE:%a' "$prompt"
		else
			stat -f 'CWD_MODE:%Lp' .
			stat -f 'PROMPT_MODE:%Lp' "$prompt"
		fi
		cp "$prompt" "$DEVIN_FAKE_PROMPT_COPY"
	fi
	echo STDIN:
	cat
} > "$DEVIN_FAKE_RECORD"
` + action + "\n"
	writeExecutable(t, filepath.Join(dir, "devin"), script)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("DEVIN_FAKE_RECORD", record)
	t.Setenv("DEVIN_FAKE_PROMPT_COPY", promptCopy)
	return record, promptCopy
}

func devinRecordedArgs(t *testing.T, record string) []string {
	t.Helper()
	raw, err := os.ReadFile(record) //nolint:gosec // path made by this test
	require.NoError(t, err)
	var args []string
	for _, line := range strings.Split(string(raw), "\n") {
		if arg, ok := strings.CutPrefix(line, "ARG:"); ok {
			args = append(args, arg)
		}
	}
	return args
}

func TestDevinSummarizer_UsesPromptFilePrivateDirectoryAndDefaultSettings(t *testing.T) {
	record, promptCopy := fakeDevin(t, `printf '%s' '{"summary":" Done ","remaining":[" Check ",""]}'`)
	got, err := newDevinSummarizer()(context.Background(), "[user] hello")
	require.NoError(t, err)
	assert.Equal(t, Summary{Text: "Done", Remaining: []string{"Check"}}, got)

	raw, err := os.ReadFile(record) //nolint:gosec // path made by this test
	require.NoError(t, err)
	text := string(raw)
	cwd, _, _ := strings.Cut(text, "\n")
	_, err = os.Stat(cwd) //nolint:gosec // test: path recorded by the controlled stand-in
	assert.True(t, os.IsNotExist(err), "the private working directory is removed")
	args := devinRecordedArgs(t, record)
	require.Len(t, args, 6)
	assert.Equal(t, []string{"-p", "--respect-workspace-trust=false", "--verbosity", "0", "--prompt-file"}, args[:5])
	assert.Equal(t, "prompt.txt", filepath.Base(args[5]))
	for _, flag := range []string{
		"--permission-mode", "dangerous", "autonomous", "--model", "--profile", "--sandbox", "--config",
	} {
		assert.NotContains(t, args, flag)
		assert.NotContains(t, text, "ARG:"+flag)
	}
	assert.Contains(t, text, "CWD_MODE:700\n")
	assert.Contains(t, text, "PROMPT_MODE:600\n")
	assert.True(t, strings.HasSuffix(text, "STDIN:\n"), "the CLI is given no prompt or excerpt on stdin: %q", text)

	prompt, err := os.ReadFile(promptCopy) //nolint:gosec // path made by this test
	require.NoError(t, err)
	assert.Equal(t, devinSummaryInstruction+"\n\nConversation excerpt:\n[user] hello", string(prompt))
	assert.Contains(t, string(prompt), summaryInstructionDetails)
	assert.NotContains(t, string(prompt), "text on standard input")
}

func TestDevinSummarizer_ExcerptByteBoundary(t *testing.T) {
	fakeDevin(t, `printf '%s' '{"summary":"Done","remaining":[]}'`)
	_, err := newDevinSummarizer()(context.Background(), strings.Repeat("s", maxDevinExcerptBytes+1))
	require.EqualError(t, err, "devin summary excerpt is too large")

	excerpt := strings.Repeat("s", maxDevinExcerptBytes)
	got, err := newDevinSummarizer()(context.Background(), excerpt)
	require.NoError(t, err, "the exact excerpt limit is accepted")
	assert.Equal(t, Summary{Text: "Done", Remaining: []string{}}, got)
}

func TestParseDevinSummaryOutput(t *testing.T) {
	for name, input := range map[string]string{
		"plain":       ` {"summary":" Done ","remaining":[" Check ",""]} `,
		"fenced json": "```json\n{\"summary\":\"Done\",\"remaining\":[\"Check\"]}\n```",
		"fenced":      "```\n{\"summary\":\"Done\",\"remaining\":[\"Check\"]}\n```",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parseDevinSummaryOutput([]byte(input))
			require.NoError(t, err)
			assert.Equal(t, Summary{Text: "Done", Remaining: []string{"Check"}}, got)
		})
	}

	for _, bad := range []string{
		"not json", `{"summary":"x"}`, `{"summary":null,"remaining":[]}`, `{"summary":"x","remaining":null}`,
		`{"summary":1,"remaining":[]}`, `{"summary":"x","remaining":[1]}`,
		`{"summary":"x","remaining":[],"extra":"secret"}`, `{"summary":"x","remaining":[]} {}`,
		"```\n```", "```json\n```",
		"```json\n{\"summary\":\"x\",\"remaining\":[]}\n```\n```json\n{\"summary\":\"x\",\"remaining\":[]}\n```",
		"text before\n```json\n{\"summary\":\"x\",\"remaining\":[]}\n```",
		"```json\n{\"summary\":\"x\",\"remaining\":[]}\n```\ntext after",
	} {
		_, err := parseDevinSummaryOutput([]byte(bad))
		require.EqualError(t, err, "devin's answer was not a summary", bad)
		assert.NotContains(t, err.Error(), "secret")
	}
	_, err := parseDevinSummaryOutput([]byte(`{"summary":" ","remaining":[]}`))
	require.EqualError(t, err, "devin's answer had no summary")

	items := []string{strings.Repeat("次", maxSummaryItemBytes)}
	for range maxSummaryRemaining + 5 {
		items = append(items, "Check")
	}
	out, _ := json.Marshal(map[string]any{"summary": strings.Repeat("日", maxSummaryTextBytes), "remaining": items})
	got, err := parseDevinSummaryOutput(out)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(got.Text), maxSummaryTextBytes+len("…"))
	assert.True(t, utf8.ValidString(got.Text))
	assert.LessOrEqual(t, len(got.Remaining[0]), maxSummaryItemBytes+len("…"))
	assert.Len(t, got.Remaining, maxSummaryRemaining)
}

func TestBoundedDevinOutput(t *testing.T) {
	w := &boundedDevinOutput{limit: 3}
	n, err := w.Write([]byte("abcd"))
	require.NoError(t, err)
	assert.Equal(t, 4, n, "the writer reports what it was handed so output keeps draining")
	assert.Equal(t, []byte("abc"), w.Bytes())
	n, err = w.Write([]byte("ef"))
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.Equal(t, []byte("abc"), w.Bytes(), "bytes past the cap are never stored")
	assert.Equal(t, 3, w.Len())
}

func TestDevinSummarizer_FixedFailures(t *testing.T) {
	for name, tt := range map[string]struct {
		action, want string
	}{
		"exit":      {`echo secret-stderr >&2; echo secret-stdout; exit 7`, "devin could not run while summarizing"},
		"no output": {`true`, "devin's answer was not a summary"},
		"malformed": {`printf '%s' 'secret-malformed'`, "devin's answer was not a summary"},
		"oversize": {`dd if=/dev/zero bs=` + strconv.Itoa(maxDevinAnswerBytes+1) + ` count=1 2>/dev/null`,
			"devin's answer could not be read"},
	} {
		t.Run(name, func(t *testing.T) {
			fakeDevin(t, tt.action)
			_, err := newDevinSummarizer()(context.Background(), "x")
			require.EqualError(t, err, tt.want)
			assert.NotContains(t, err.Error(), "secret")
		})
	}
	t.Run("missing binary", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		_, err := newDevinSummarizer()(context.Background(), "x")
		require.EqualError(t, err, "devin CLI was not found on the panemux host")
	})
	t.Run("prompt file setup", func(t *testing.T) {
		record, _ := fakeDevin(t, "exit 99")
		fileops.SetOpsForTest(t, (&fileops.Spy{WriteErr: os.ErrPermission}).Ops())
		_, err := newDevinSummarizer()(context.Background(), "x")
		require.EqualError(t, err, "devin summary files could not be prepared")
		_, statErr := os.Stat(record)
		assert.True(t, os.IsNotExist(statErr), "the CLI never starts when its prompt cannot be written")
	})
}

func TestDevinSummarizer_ContextDeadline(t *testing.T) {
	fakeDevin(t, "sleep 30")
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err := newDevinSummarizer()(ctx, "x")
	require.EqualError(t, err, "devin did not finish summarizing in time")
}

func TestDevinSummarizer_DirectoryFailuresStopBeforeExecution(t *testing.T) {
	for _, stage := range []string{"temporary root", "private cwd"} {
		t.Run(stage, func(t *testing.T) {
			record, _ := fakeDevin(t, "exit 99")
			root := filepath.Join(t.TempDir(), "private-summary")
			dirs := devinSummaryDirs{
				mkdirTemp: func(_, _ string) (string, error) {
					if stage == "temporary root" {
						return "", &os.PathError{Op: "mkdir", Path: "/workspace/private/secret", Err: os.ErrPermission}
					}
					return root, os.Mkdir(root, 0o700)
				},
				mkdir: func(_ string, _ os.FileMode) error {
					return &os.PathError{Op: "mkdir", Path: "/workspace/private/secret", Err: os.ErrPermission}
				},
			}
			got, err := newDevinSummarizerWithDirs(dirs)(context.Background(), "[user] hello")
			require.EqualError(t, err, "devin summary directory could not be created")
			assert.Equal(t, Summary{}, got)
			_, err = os.Stat(record)
			assert.True(t, os.IsNotExist(err), "CLI must not start when private directory setup fails")
			_, err = os.Stat(root)
			assert.True(t, os.IsNotExist(err), "any partially prepared directory must be removed")
		})
	}
}

func TestDevinSummarizer_CancellationKillsProcessGroup(t *testing.T) {
	assertSummarizerCancellationKillsProcessGroup(t, func(pidFile string) SummarizeFunc {
		fakeDevin(t, "sleep 30 &\necho $! > '"+pidFile+"'\nwait")
		return newDevinSummarizer()
	}, "devin did not finish summarizing in time")
}

func TestDevinSummaryRunner(t *testing.T) {
	runner := devinSummaryRunner{}
	assert.Equal(t, devinSummaryInstruction, runner.version())
	assert.NotEmpty(t, runner.version())
	assert.Empty(t, runner.unexpectedModelWarning("model-x-1"), "devin uses the operator's own model setting")
	assert.NotNil(t, runner.newSummarizer())
}
