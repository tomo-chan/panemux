package agy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/adapters/drivers/agy"
	"panemux/internal/cachedir"
	"panemux/internal/session"
)

func agySSHDConfigFromEnv(t *testing.T) session.SSHConfig {
	t.Helper()
	addr := os.Getenv("PANEMUX_SSHD_ADDR")
	if addr == "" {
		t.Skip("needs the sshd container that `make test-sshd` starts")
	}
	host, portText, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	return session.SSHConfig{
		Host: host, Port: port, User: os.Getenv("PANEMUX_SSHD_USER"),
		KeyFile: os.Getenv("PANEMUX_SSHD_KEY"), KnownHostsFile: os.Getenv("PANEMUX_SSHD_KNOWN_HOSTS"),
	}
}

func agySQLStringForTest(value string) string {
	return strings.ReplaceAll(value, "'", "''")
}

const agySummariesSchemaForSSHTest = "CREATE TABLE conversation_summaries (" +
	"conversation_id TEXT PRIMARY KEY, title TEXT NOT NULL DEFAULT '', preview TEXT NOT NULL DEFAULT '', " +
	"step_count INTEGER NOT NULL DEFAULT 0, last_modified_time DATETIME NOT NULL, workspace_uris TEXT NOT NULL, " +
	"status TEXT NOT NULL DEFAULT '', source TEXT NOT NULL DEFAULT '', project_id TEXT NOT NULL DEFAULT '', " +
	"agent_name TEXT NOT NULL DEFAULT '', parent_conversation_id TEXT NOT NULL DEFAULT '', " +
	"nesting_depth INTEGER NOT NULL DEFAULT 0, battle_id TEXT NOT NULL DEFAULT '', " +
	"winning_conversation_id TEXT NOT NULL DEFAULT '', not_fully_idle NUMERIC NOT NULL DEFAULT 0, " +
	"killed NUMERIC NOT NULL DEFAULT 0, last_user_input_time DATETIME NOT NULL, " +
	"last_user_input_step_index INTEGER NOT NULL DEFAULT -1, app_data_dir TEXT NOT NULL DEFAULT '', " +
	"raw_summary BLOB, group_id TEXT NOT NULL DEFAULT '');"

// The cache path is panemux-host data embedded in the collection script, not a
// remote command or filename. A real sshd exec channel checks that its shell
// and SQL quoting survive login-shell output and dash exactly as composed.
func TestSSHDAgyCollectionPrefilterUsesPanemuxCacheLocation(t *testing.T) {
	cache := "/tmp/panemux cache 日本@~+';$`x`"
	cachedir.SetForTest(t, cache)
	conn, err := session.DialCommandConn(agySSHDConfigFromEnv(t))
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err = conn.Run(ctx, `mkdir -p "$HOME/.gemini/antigravity-cli"`, nil)
	require.NoError(t, err)

	now := time.Now().Unix()
	var schema strings.Builder
	schema.WriteString(agySummariesSchemaForSSHTest)
	insert := func(id, workspaces string, modified int64) {
		workspaceSQL := agySQLStringForTest(workspaces)
		fmt.Fprintf(&schema, "INSERT INTO conversation_summaries"+
			"(conversation_id,last_modified_time,workspace_uris,status,parent_conversation_id,nesting_depth,"+
			"not_fully_idle,killed,last_user_input_time) VALUES "+
			"('%s',datetime(%d,'unixepoch'),'%s','CASCADE_RUN_STATUS_IDLE','',0,0,0,datetime(%d,'unixepoch'));",
			id, modified, workspaceSQL, modified)
	}
	insert("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", `["file:///workspace/user/project"]`, now-30)
	summaryPath := cache + "/panemux/agy-summary/panemux-agy-summary-123456/cwd"
	rawURI := "file://" + summaryPath
	encodedURI := (&url.URL{Scheme: "file", Path: summaryPath}).String()
	for i := 0; i < 100; i++ {
		rawJSON, rawErr := json.Marshal([]string{rawURI})
		require.NoError(t, rawErr)
		encodedJSON, encodedErr := json.Marshal([]string{encodedURI})
		require.NoError(t, encodedErr)
		insert(fmt.Sprintf("55555555-5555-4555-8555-%012d", i), string(rawJSON), now+100+int64(i))
		insert(fmt.Sprintf("66666666-6666-4666-8666-%012d", i), string(encodedJSON), now+300+int64(i))
	}
	_, err = conn.Run(ctx,
		`sqlite3 "$HOME/.gemini/antigravity-cli/conversation_summaries.db"`,
		strings.NewReader(schema.String()),
	)
	require.NoError(t, err)

	sections := agy.Driver{}.Sections()
	require.Len(t, sections, 2)
	script := `if stat -c %Y / >/dev/null 2>&1; then
mtime() { stat -c '%Y %s' "$1"; }
else
mtime() { stat -f '%m %z' "$1"; }
fi
` + sections[1].Script
	out, err := conn.Run(ctx, "sh -s", strings.NewReader(script))
	require.NoError(t, err)
	assert.Contains(t, string(out), "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	assert.NotContains(t, string(out), "55555555-5555-4555-8555-")
	assert.NotContains(t, string(out), "66666666-6666-4666-8666-")
}
