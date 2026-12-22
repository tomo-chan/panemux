package codex

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"

	"panemux/internal/ports"
)

// codexRolloutSessionID is the session ID a rollout's name ends in.
var codexRolloutSessionID = regexp.MustCompile(
	`-([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})\.jsonl$`,
)

// Locate finds the rollout the process has open.
func (Driver) Locate(h ports.WorkdirHost, pid int) (ports.WorkdirSession, bool, error) {
	paths, err := h.OpenFiles(pid)
	if err != nil {
		return ports.WorkdirSession{}, false, err //nolint:wrapcheck // preserve the open-files lookup error
	}
	rollout, ok := codexSessionPath(paths)
	if !ok {
		return ports.WorkdirSession{}, false, nil
	}
	s := ports.WorkdirSession{Host: h.HostKey(), Agent: AgentID, PID: pid, Log: rollout}
	if m := codexRolloutSessionID.FindStringSubmatch(filepath.Base(rollout)); m != nil {
		s.SessionID = m[1]
	}
	return s, true, nil
}

// Workdirs reads the rollout's working directory, finding the rollout by the
// process when the session does not name it.
func (d Driver) Workdirs(h ports.WorkdirHost, s ports.WorkdirSession) ([]string, error) {
	if s.Log == "" {
		located, ok, err := d.Locate(h, s.PID)
		if err != nil || !ok {
			return nil, err //nolint:wrapcheck // preserve the open-files lookup error
		}
		s.Log = located.Log
	}
	cwd, err := h.CachedFileCWD(ports.WorkdirLogRead{
		Path: ports.AbsoluteWorkdirPath(s.Log), Parse: parseCodexSessionCWD,
		Namespace: AgentID, Label: "codex session log",
	})
	if err != nil || cwd == "" {
		return nil, err //nolint:wrapcheck // preserve the cached log read error
	}
	return []string{cwd}, nil
}

func codexSessionPath(paths []string) (string, bool) {
	for _, path := range paths {
		if strings.Contains(path, "/.codex/sessions/") && strings.HasSuffix(path, ".jsonl") {
			return path, true
		}
	}
	return "", false
}

type codexSessionRecord struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

func parseCodexSessionCWD(data []byte) (string, error) {
	var latestTurnCWD string
	var sessionMetaCWD string
	var latestExecWorkdir string
	forEachJSONLRecord(data, func(line []byte) {
		var rec codexSessionRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			return
		}
		execWorkdir, turnCWD, metaCWD := codexSessionRecordCWD(rec)
		if execWorkdir != "" {
			latestExecWorkdir = execWorkdir
		}
		if turnCWD != "" {
			latestTurnCWD = turnCWD
		}
		if metaCWD != "" && sessionMetaCWD == "" {
			sessionMetaCWD = metaCWD
		}
	})
	// Codex may keep both process cwd and turn/session metadata pinned to the
	// original pane directory while tool calls run inside a sibling worktree.
	// The latest exec_command workdir is therefore the strongest signal.
	if latestExecWorkdir != "" {
		return latestExecWorkdir, nil
	}
	if latestTurnCWD != "" {
		return latestTurnCWD, nil
	}
	return sessionMetaCWD, nil
}

func codexSessionRecordCWD(rec codexSessionRecord) (execWorkdir, turnCWD, metaCWD string) {
	switch rec.Type {
	case "turn_context":
		return "", parsePayloadCWD(rec.Payload), ""
	case "session_meta":
		return "", "", parsePayloadCWD(rec.Payload)
	case codexResponseItem:
		return parseExecCommandWorkdir(rec.Payload), "", ""
	default:
		return "", "", ""
	}
}

func parsePayloadCWD(raw json.RawMessage) string {
	type payloadWithCWD struct {
		Cwd string `json:"cwd"`
	}

	var payload payloadWithCWD
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	return payload.Cwd
}

func parseExecCommandWorkdir(raw json.RawMessage) string {
	type responseItemPayload struct {
		Type      string `json:"type"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	type commandArguments struct {
		Workdir string `json:"workdir"`
	}

	var payload responseItemPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	if payload.Type != codexItemFunctionCall || payload.Name != "exec_command" || payload.Arguments == "" {
		return ""
	}

	var args commandArguments
	if err := json.Unmarshal([]byte(payload.Arguments), &args); err != nil {
		return ""
	}
	return args.Workdir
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
