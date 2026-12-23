package agy

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"panemux/internal/ports"
)

var validAgyConversationID = regexp.MustCompile(
	`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`,
)

// validAgyPaneWorkdirPath is the absolute-path allowlist panemux applies to
// every host-reported path before it can influence pane metadata.
var validAgyPaneWorkdirPath = regexp.MustCompile(`^(/[^;|&$` + "`" + `'"<>()\[\]{}!\\\x00-\x1f\x7f]*)+$`)

// Locate finds the conversation whose presence lock or per-conversation
// database pid holds open.
func (Driver) Locate(h ports.WorkdirHost, pid int) (ports.WorkdirSession, bool, error) {
	files, err := h.OpenFiles(pid)
	if err != nil {
		return ports.WorkdirSession{}, false, err //nolint:wrapcheck // preserve the host lookup error
	}
	conversationDB := ""
	for _, file := range files {
		sessionID, presence, ok := agyConversationIDFromOpenPath(file)
		if !ok {
			continue
		}
		if presence {
			return ports.WorkdirSession{Host: h.HostKey(), Agent: AgentID, SessionID: sessionID, PID: pid}, true, nil
		}
		if conversationDB == "" {
			conversationDB = sessionID
		}
	}
	if conversationDB != "" {
		return ports.WorkdirSession{Host: h.HostKey(), Agent: AgentID, SessionID: conversationDB, PID: pid}, true, nil
	}
	return ports.WorkdirSession{}, false, nil
}

func agyConversationIDFromOpenPath(path string) (sessionID string, presence bool, ok bool) {
	slash := strings.LastIndex(path, "/")
	if slash < 0 {
		return "", false, false
	}
	dir, base := path[:slash], path[slash+1:]
	presence = strings.HasSuffix(dir, "/.gemini/antigravity-cli/presence")
	conversationDB := strings.HasSuffix(dir, "/.gemini/antigravity-cli/conversations")
	switch {
	case presence && strings.HasSuffix(base, ".lock"):
		base = strings.TrimSuffix(base, ".lock")
	case conversationDB && strings.HasSuffix(base, ".db"):
		base = strings.TrimSuffix(base, ".db")
	default:
		return "", false, false
	}
	return base, presence, validAgyConversationID.MatchString(base)
}

// Workdirs are the session's workspace_uris first, then its subagents' in
// descendant-depth order. The scalar port returns one line, so the fixed
// recursive SQL prefixes each row with that depth and joins rows with tabs;
// JSON strings cannot contain a raw tab. Go sorts the prefixes because SQL
// aggregate input order is unspecified. When no workspace is recorded, the
// process cwd already collected for the session is the fallback.
func (d Driver) Workdirs(h ports.WorkdirHost, s ports.WorkdirSession) ([]string, error) {
	if s.SessionID == "" {
		located, ok, err := d.Locate(h, s.PID)
		if err != nil || !ok {
			return nil, err
		}
		s.SessionID = located.SessionID
	}
	if !validAgyConversationID.MatchString(s.SessionID) {
		return nil, errors.New("invalid agy conversation ID")
	}

	var workdirs []string
	dbPath := ports.HomeWorkdirPath(".gemini/antigravity-cli", "conversation_summaries.db")
	exists, err := h.FileExists(dbPath)
	if err != nil {
		return nil, fmt.Errorf("stat agy conversation summaries db: %w", err)
	}
	if exists {
		answer, err := h.SQLiteScalar(dbPath, agyWorkspacesQuery(s.SessionID))
		if err != nil {
			if !errors.Is(err, exec.ErrNotFound) {
				return nil, fmt.Errorf("query agy conversation workspaces: %w", err)
			}
		} else {
			workdirs = appendAgyWorkdirs(workdirs, agyWorkspacePathsByDepth(answer)...)
		}
	}
	if len(workdirs) == 0 && validAgyPaneWorkdirPath.MatchString(s.CWD) {
		workdirs = append(workdirs, s.CWD)
	}
	return workdirs, nil
}

func agyWorkspacesQuery(sessionID string) string {
	quoted := "'" + sessionID + "'"
	return "WITH RECURSIVE descendants(id, depth) AS (" +
		"SELECT " + quoted + ", 0 UNION " +
		"SELECT c.conversation_id, descendants.depth + 1 FROM conversation_summaries c " +
		"JOIN descendants ON c.parent_conversation_id = descendants.id WHERE descendants.depth < 16" +
		") SELECT coalesce(group_concat(" +
		"printf('%02d', descendants.depth) || descendants.id || " +
		"replace(replace(coalesce(c.workspace_uris, ''), char(10), ''), char(13), ''), char(9)), '') " +
		"FROM descendants JOIN conversation_summaries c ON c.conversation_id = descendants.id"
}

type agyWorkspaceRow struct {
	id        string
	workspace string
	depth     int
}

func agyWorkspacePathsByDepth(answer string) []string {
	const prefixLen = 2 + 36 // two depth digits and one UUID
	rows := make([]agyWorkspaceRow, 0, 8)
	for _, row := range strings.Split(answer, "\t") {
		if len(row) <= prefixLen {
			continue
		}
		depth, err := strconv.Atoi(row[:2])
		id := row[2:prefixLen]
		if err != nil || !validAgyConversationID.MatchString(id) {
			continue
		}
		rows = append(rows, agyWorkspaceRow{depth: depth, id: id, workspace: row[prefixLen:]})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].depth != rows[j].depth {
			return rows[i].depth < rows[j].depth
		}
		return rows[i].id < rows[j].id
	})
	var paths []string
	for _, row := range rows {
		paths = appendAgyWorkdirs(paths, agyWorkspacePaths(row.workspace)...)
	}
	return paths
}

func appendAgyWorkdirs(workdirs []string, additions ...string) []string {
	for _, addition := range additions {
		duplicate := false
		for _, existing := range workdirs {
			if existing == addition {
				duplicate = true
				break
			}
		}
		if !duplicate {
			workdirs = append(workdirs, addition)
		}
	}
	return workdirs
}

func agyWorkspacePaths(workspaceURIs string) []string {
	var uris []string
	if err := json.Unmarshal([]byte(workspaceURIs), &uris); err != nil {
		return nil
	}
	var paths []string
	for _, raw := range uris {
		uri, err := url.Parse(raw)
		if err != nil || uri.Scheme != "file" || uri.Host != "" && uri.Host != "localhost" {
			continue
		}
		if validAgyPaneWorkdirPath.MatchString(uri.Path) {
			paths = appendAgyWorkdirs(paths, uri.Path)
		}
	}
	return paths
}
