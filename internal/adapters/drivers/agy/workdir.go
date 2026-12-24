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

const (
	agyFileURIScheme    = "file"
	agyLocalhostURIHost = "localhost"
)

var validAgyConversationID = regexp.MustCompile(
	`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`,
)

// validAgyPaneWorkdirPath is the absolute-path allowlist panemux applies to
// every host-reported path before it can influence pane metadata.
var validAgyPaneWorkdirPath = regexp.MustCompile(`^(/[^;|&$` + "`" + `'"<>()\[\]{}!\\\x00-\x1f\x7f]*)+$`)

// Locate finds the conversation whose presence lock or per-conversation
// database pid holds open. The host port anchors the real home state directory
// and returns paths relative to it. More than one distinct conversation is
// ambiguous, so fd enumeration order is never a tie-breaker.
func (Driver) Locate(h ports.WorkdirHost, pid int) (ports.WorkdirSession, bool, error) {
	files, err := h.OpenHomeFiles(pid, ".gemini/antigravity-cli")
	if err != nil {
		return ports.WorkdirSession{}, false, err //nolint:wrapcheck // preserve the host lookup error
	}
	ids := make(map[string]bool, len(files))
	for _, file := range files {
		sessionID, ok := agyConversationIDFromOpenPath(file)
		if ok {
			ids[sessionID] = true
		}
	}
	if len(ids) != 1 {
		return ports.WorkdirSession{}, false, nil
	}
	sessionID := ""
	for id := range ids {
		sessionID = id
	}
	return ports.WorkdirSession{Host: h.HostKey(), Agent: AgentID, SessionID: sessionID, PID: pid}, true, nil
}

func agyConversationIDFromOpenPath(path string) (sessionID string, ok bool) {
	parts := strings.Split(path, "/")
	if len(parts) != 2 {
		return "", false
	}
	base := parts[1]
	switch parts[0] {
	case "presence":
		if !strings.HasSuffix(base, ".lock") {
			return "", false
		}
		base = strings.TrimSuffix(base, ".lock")
	case "conversations":
		if !strings.HasSuffix(base, ".db") {
			return "", false
		}
		base = strings.TrimSuffix(base, ".db")
	default:
		return "", false
	}
	return base, validAgyConversationID.MatchString(base)
}

// Workdirs are the session's workspace_uris first, then its subagents' in
// descendant-depth order. The scalar port returns one line, so the fixed
// recursive SQL prefixes each row with that depth and joins rows with tabs
// after removing raw tab and CR/LF characters. Raw tabs are valid insignificant
// JSON whitespace but cannot occur inside a valid JSON string, so removing them
// preserves valid JSON while keeping the row delimiter unambiguous. Go sorts
// the prefixes because SQL aggregate input order is unspecified.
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
		"replace(replace(replace(coalesce(c.workspace_uris, ''), char(10), ''), char(13), ''), char(9), ''), char(9)), '') " +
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
		if err != nil || uri.Scheme != agyFileURIScheme || uri.Host != "" && uri.Host != agyLocalhostURIHost {
			continue
		}
		if validAgyPaneWorkdirPath.MatchString(uri.Path) {
			paths = appendAgyWorkdirs(paths, uri.Path)
		}
	}
	return paths
}
