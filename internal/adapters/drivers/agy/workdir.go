package agy

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"strings"

	"panemux/internal/ports"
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
	for _, file := range files {
		if sessionID, ok := agyConversationIDFromOpenPath(file); ok {
			return ports.WorkdirSession{Host: h.HostKey(), Agent: AgentID, SessionID: sessionID, PID: pid}, true, nil
		}
	}
	return ports.WorkdirSession{}, false, nil
}

func agyConversationIDFromOpenPath(path string) (string, bool) {
	var base string
	switch {
	case strings.Contains(path, "/.gemini/antigravity-cli/presence/") && strings.HasSuffix(path, ".lock"):
		base = path[strings.LastIndex(path, "/")+1:]
		base = strings.TrimSuffix(base, ".lock")
	case strings.Contains(path, "/.gemini/antigravity-cli/conversations/") && strings.HasSuffix(path, ".db"):
		base = path[strings.LastIndex(path, "/")+1:]
		base = strings.TrimSuffix(base, ".db")
	default:
		return "", false
	}
	return base, validAgyConversationID.MatchString(base)
}

// Workdirs are the session's workspace_uris first, then its subagents' in
// nesting order. The scalar port returns one line, so the fixed recursive SQL
// joins each row's JSON array with tabs; JSON strings cannot contain a raw
// tab. When no workspace is recorded, the process cwd already collected for
// the session is the fallback.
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
			for _, row := range strings.Split(answer, "\t") {
				workdirs = appendAgyWorkdirs(workdirs, agyWorkspacePaths(row)...)
			}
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
		"), ordered AS (" +
		"SELECT c.workspace_uris AS workspace_uris, " +
		"CASE WHEN c.conversation_id = " + quoted + " THEN 0 ELSE 1 END AS subagent, c.nesting_depth AS depth " +
		"FROM conversation_summaries c WHERE c.conversation_id IN (SELECT id FROM descendants)" +
		") SELECT coalesce(group_concat(" +
		"replace(replace(coalesce(workspace_uris, ''), char(10), ''), char(13), ''), char(9)), '') " +
		"FROM (SELECT workspace_uris FROM ordered ORDER BY subagent, depth)"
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

func firstAgyWorkspace(workspaceURIs string) string {
	paths := agyWorkspacePaths(workspaceURIs)
	if len(paths) == 0 {
		return ""
	}
	return paths[0]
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
