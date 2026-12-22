package claude

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"panemux/internal/ports"
)

var claudeBashCDPattern = regexp.MustCompile(`(?:^|&&)\s*cd\s+((?:"[^"]+"|'[^']+'|[^&|;]+))\s*&&`)

// Locate reads the state file Claude Code keeps for the process.
func (Driver) Locate(h ports.WorkdirHost, pid int) (ports.WorkdirSession, bool, error) {
	files, err := h.ReadProcessFiles(".claude/sessions", ".json", pid)
	if err != nil {
		return ports.WorkdirSession{}, false, err //nolint:wrapcheck // preserve the host lookup error
	}
	for _, file := range files {
		state, problem, _, mistyped := ParseClaudeState(file.Data)
		// The first file whose pid is the process's decides, usable or not,
		// unless its cwd or sessionId is of another type: Go's struct
		// decoding passed over such a file before the parsers were merged.
		invalid := problem == ClaudeStateNotJSON || problem == ClaudeStateInvalidPID
		if invalid || mistyped || state.PID != pid {
			continue
		}
		if problem != "" || state.CWD == "" {
			return ports.WorkdirSession{}, false, nil
		}
		return ports.WorkdirSession{
			Host: h.HostKey(), Agent: AgentID, SessionID: state.SessionID,
			PID: pid, CWD: state.CWD,
		}, true, nil
	}
	return ports.WorkdirSession{}, false, nil
}

// Workdirs reads the session's transcript and every Task subagent transcript
// beside it. Claude Code records delegated subagent activity in separate
// per-agent transcripts under a "subagents" directory next to the parent
// transcript; a subagent that works in a worktree never touches the parent's
// recorded cwd, so the pane header would otherwise fall back to the base
// working directory.
func (Driver) Workdirs(h ports.WorkdirHost, s ports.WorkdirSession) ([]string, error) {
	sessionID := s.SessionID
	if sessionID == "" || s.CWD == "" || !validClaudeSessionID.MatchString(sessionID) {
		return nil, nil
	}
	lookup := ports.HomeSubdirFileLookup{
		Root:         ".claude/projects",
		PreferredDir: claudeProjectDirName(s.CWD),
		Filename:     sessionID + ".jsonl",
		Key:          sessionID,
		Label:        "claude transcript",
	}
	var cwds []string
	for dir := range h.HomeSubdirFileDirs(lookup) {
		cwds = claudeTranscriptCWDsUnder(h, dir, sessionID)
		if len(cwds) > 0 {
			break
		}
	}
	return cwds, nil
}

func claudeTranscriptCWDsUnder(h ports.WorkdirHost, dir ports.WorkdirPath, sessionID string) []string {
	var cwds []string
	seen := map[string]bool{}
	add := func(path ports.WorkdirPath) {
		cwd, err := h.CachedFileCWD(ports.WorkdirLogRead{
			Path: path, Parse: parseClaudeProjectCWD,
			Namespace: AgentID, Label: "claude transcript", MissingIsEmpty: true,
		})
		if err != nil || cwd == "" || seen[cwd] {
			return
		}
		seen[cwd] = true
		cwds = append(cwds, cwd)
	}
	add(dir.Join(sessionID + ".jsonl"))
	subagents := dir.Join(sessionID, "subagents")
	names, err := h.ListFileNames(subagents, ".jsonl")
	if err != nil {
		return cwds
	}
	for _, name := range names {
		add(subagents.Join(name))
	}
	return cwds
}

// claudeProjectDirName derives the ~/.claude/projects subdirectory Claude Code
// stores a session's transcript in: every path separator and every dot becomes
// a dash. This is observed behavior, not a documented interface.
func claudeProjectDirName(cwd string) string {
	name := strings.ReplaceAll(filepath.Clean(cwd), string(filepath.Separator), "-")
	return strings.ReplaceAll(name, ".", "-")
}

// parseClaudeProjectCWD resolves the effective working directory for a Claude
// transcript, in priority order: the latest Bash `cd X && ...` target, then
// the latest top-level `cwd` field, then the latest non-auxiliary file-touch
// path. A Bash-cd target remains authoritative until a later one replaces it.
func parseClaudeProjectCWD(data []byte) (string, error) {
	var latestCWD string
	var latestBashCDPath string
	var latestFileTouchPath claudePathCandidate
	forEachJSONLRecord(data, func(line []byte) {
		cwd, candidate := claudeRecordPath(line)
		if cwd != "" {
			latestCWD = cwd
		}
		if candidate.Path == "" {
			return
		}
		if candidate.IsDir {
			latestBashCDPath = candidate.Path
		} else {
			latestFileTouchPath = candidate
		}
	})
	if latestBashCDPath != "" {
		return latestBashCDPath, nil
	}
	if latestCWD != "" {
		return latestCWD, nil
	}
	if latestFileTouchPath.Path == "" {
		return "", nil
	}
	return filepath.Dir(latestFileTouchPath.Path), nil
}

type claudeProjectRecord struct {
	Type     string `json:"type"`
	CWD      string `json:"cwd"`
	Snapshot struct {
		TrackedFileBackups map[string]json.RawMessage `json:"trackedFileBackups"`
	} `json:"snapshot"`
	Message struct {
		Content []json.RawMessage `json:"content"`
	} `json:"message"`
}

type claudePathCandidate struct {
	Path  string
	IsDir bool
}

func claudeRecordPath(line []byte) (string, claudePathCandidate) {
	var rec claudeProjectRecord
	if err := json.Unmarshal(line, &rec); err != nil {
		return "", claudePathCandidate{}
	}

	switch rec.Type {
	case "file-history-snapshot":
		return rec.CWD, claudePathCandidate{Path: latestClaudeTrackedPath(rec.Snapshot.TrackedFileBackups)}
	case "assistant":
		return rec.CWD, latestClaudeToolPath(rec.Message.Content)
	default:
		return rec.CWD, claudePathCandidate{}
	}
}

func latestClaudeTrackedPath(backups map[string]json.RawMessage) string {
	paths := make([]string, 0, len(backups))
	for path := range backups {
		if isClaudeAuxiliaryPath(path) {
			continue
		}
		paths = append(paths, path)
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		return ""
	}
	return paths[len(paths)-1]
}

func latestClaudeToolPath(content []json.RawMessage) claudePathCandidate {
	latest := claudePathCandidate{}
	for _, item := range content {
		if path := claudeToolPath(item); path.Path != "" {
			latest = path
		}
	}
	return latest
}

func claudeToolPath(raw json.RawMessage) claudePathCandidate {
	type toolUseContent struct {
		Type  string          `json:"type"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	}
	type fileInput struct {
		FilePath string `json:"file_path"`
	}
	type bashInput struct {
		Command string `json:"command"`
	}

	var item toolUseContent
	if err := json.Unmarshal(raw, &item); err != nil || item.Type != "tool_use" {
		return claudePathCandidate{}
	}

	switch item.Name {
	case toolRead, toolEdit, toolWrite, toolMultiEdit, toolNotebookEdit:
		var input fileInput
		if err := json.Unmarshal(item.Input, &input); err != nil {
			return claudePathCandidate{}
		}
		if input.FilePath == "" || isClaudeAuxiliaryPath(input.FilePath) {
			return claudePathCandidate{}
		}
		return claudePathCandidate{Path: input.FilePath}
	case "Bash":
		var input bashInput
		if err := json.Unmarshal(item.Input, &input); err != nil {
			return claudePathCandidate{}
		}
		path := claudeBashCommandDir(input.Command)
		if path == "" {
			return claudePathCandidate{}
		}
		return claudePathCandidate{Path: path, IsDir: true}
	default:
		return claudePathCandidate{}
	}
}

func isClaudeAuxiliaryPath(path string) bool {
	return strings.Contains(path, "/.claude/")
}

func claudeBashCommandDir(command string) string {
	matches := claudeBashCDPattern.FindStringSubmatch(command)
	if len(matches) < 2 {
		return ""
	}
	return strings.Trim(strings.TrimSpace(matches[1]), `"'`)
}

// forEachJSONLRecord iterates over already-buffered JSONL data without using
// bufio.Scanner, so it cannot surface Scanner's token-size limit. It also
// preserves a final unterminated record.
func forEachJSONLRecord(data []byte, fn func([]byte)) {
	for len(data) > 0 {
		line := data
		if idx := bytes.IndexByte(data, '\n'); idx >= 0 {
			line = data[:idx]
			data = data[idx+1:]
		} else {
			data = nil
		}

		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) == 0 {
			continue
		}
		fn(line)
	}
}
