package agy

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// Antigravity CLI tasks (issue #588). An interactive agy process's
// conversation is the presence lock or per-conversation database it holds
// open under ~/.gemini/antigravity-cli. conversation_summaries.db carries
// the vendor run status and workspace URIs; the transcript's last step says
// whether a user input or model step is still being acted on. Checked only
// against read-only real data shapes, never by starting a conversation.

const (
	agySectionOpen          = "open"
	agySectionConversations = "conversations"
)

var validAgyConversationID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func (Driver) Sections() []ports.CollectSection {
	return []ports.CollectSection{
		{Name: agySectionOpen, Stage: ports.StageLive, Script: agyOpenScript},
		{Name: agySectionConversations, Stage: ports.StageStopped, Script: agyConversationsScript},
	}
}

func (Driver) ProcessHints() []string { return []string{AgentID} }

func (Driver) NewCollection() ports.AgentCollection { return &Collected{} }

func (Driver) StateNote(input ports.StateNoteInput) string {
	switch input.State {
	case domainagent.StateRun:
		return "Antigravity CLI has no conversation of its own yet: it is starting up or waiting for its first instruction."
	case domainagent.StateWait:
		return "Antigravity CLI is waiting for an answer to its ask_question tool. A tool permission prompt cannot be told from other work yet."
	case domainagent.StateUnknown:
		return "Antigravity CLI's summary database does not say whether a turn is in progress, and the end of its transcript does not say either."
	}
	return ""
}

// agyOpenScript prints one "<pid>\t<etime>" row for every agy program, then
// one row per top-level conversation file it holds open:
//
//	<pid>\t<etime>\t<conversation ID>\t<mtime> <size>\t<status>\t<modified>
//	\t<last user input>\t<parent ID>\t<not idle>\t<killed>\t<workspace JSON>
//	\t<last transcript line>
//
// The ID is restricted to the UUID shape in the shell before entering SQL;
// sqlite3 reads the summaries database read-only with stdin closed. The
// transcript line is bounded and decoded as JSON in Go; it is never executed
// or interpreted by the shell.
const agyOpenScript = `db="$HOME/.gemini/antigravity-cli/conversation_summaries.db"
tab=$(printf '\t')
agy_procs=$(
ps -U "$uid" -o pid=,etime=,command= 2>/dev/null |
while read -r pid et cmd; do
	x=$(exe "$pid" 2>/dev/null)
	if [ -z "$x" ]; then x=${cmd%% *}; fi
	printf '%s\t%s\t%s\n' "$pid" "$et" "$x"
done |
awk -F '\t' '{ n = $3; sub(/.*\//, "", n); if (n == "` + AgentID + `" || n ~ /^` + AgentID + `-/) print $1, $2 }'
)
if [ -n "$agy_procs" ]; then
	printf '%s\n' "$agy_procs" | awk '{ printf "%s\t%s\n", $1, $2 }'
	if [ "$(uname -s 2>/dev/null)" != Darwin ] && [ -d /proc/$$/fd ]; then
		printf '%s\n' "$agy_procs" | while read -r pid et; do
			for fd in "/proc/$pid/fd"/*; do
				p=$(readlink "$fd" 2>/dev/null) || continue
				p=$(exe_value_safe "$p") || continue
				case $p in
				*/.gemini/antigravity-cli/presence/*.lock|*/.gemini/antigravity-cli/conversations/*.db)
					printf '%s\t%s\t%s\n' "$pid" "$et" "$p" ;;
				esac
			done
		done
	else
		agy_pids=$(printf '%s\n' "$agy_procs" |
			awk '$1 ~ /^[0-9]+$/ { if (s != "") s = s ","; s = s $1 } END { print s }')
		if [ -n "$agy_pids" ]; then
			{
				printf '%s\n' "$agy_procs" | awk '{ printf "E\t%s\t%s\n", $1, $2 }'
				lsof -n -P -p "$agy_pids" -Fpn 2>/dev/null | lsof_names_without_controls
			} | awk '
				/^E\t/ { split($0, a, "\t"); if (length(a) >= 3) et[a[2]] = a[3]; next }
				/^p[0-9]+$/ { pid = substr($0, 2); next }
				/^n/ && pid != "" && (pid in et) {
					p = substr($0, 2)
					if (p ~ /\/\.gemini\/antigravity-cli\/presence\/[^\/]+\.lock$/ ||
						p ~ /\/\.gemini\/antigravity-cli\/conversations\/[^\/]+\.db$/) {
						printf "%s\t%s\t%s\n", pid, et[pid], p
					}
				}'
		fi
	fi | while IFS="$tab" read -r pid et p; do
		id=${p##*/}
		id=${id%.lock}
		id=${id%.db}
		case $id in *[!0-9a-fA-F-]*|'') continue ;; esac
		case $id in ????????-????-????-????-????????????) ;; *) continue ;; esac
		transcript="$HOME/.gemini/antigravity-cli/brain/$id/.system_generated/logs/transcript.jsonl"
		t=$(mtime "$transcript" 2>/dev/null) || t=
		meta="$tab$tab$tab$tab$tab$tab"
		if [ -f "$db" ]; then
			q="select coalesce(status, '') || char(9) || coalesce(strftime('%s', last_modified_time), '') || char(9)"
			q="$q || coalesce(strftime('%s', last_user_input_time), '') || char(9) || coalesce(parent_conversation_id, '') || char(9)"
			q="$q || coalesce(not_fully_idle, 0) || char(9) || coalesce(killed, 0) || char(9)"
			q="$q || replace(replace(coalesce(workspace_uris, ''), char(10), ''), char(13), '')"
			q="$q from conversation_summaries where conversation_id = '$id' limit 1"
			row=$(sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null | head -n 1)
			if [ -n "$row" ]; then meta=$row; fi
		fi
		last=$(tail -c 1048576 "$transcript" 2>/dev/null | awk '$0 != "" { last = substr($0, 1, 65536) } END { printf "%s", last }')
		printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$pid" "$et" "$id" "$t" "$meta" "$last"
	done
fi
`

// agyConversationsScript prints
// "<summary mtime>\t<conversation ID>\t<transcript mtime> <size>\t<status>\t<workspace JSON>"
// for top-level conversations modified in the last seven days, newest first,
// at most 100 of them. The query is constant; IDs are validated in the shell
// before they are used to name transcript files, and again in Go.
const agyConversationsScript = `db="$HOME/.gemini/antigravity-cli/conversation_summaries.db"
tab=$(printf '\t')
if [ -f "$db" ]; then
	q="select coalesce(strftime('%s', last_modified_time), '') || char(9) || conversation_id || char(9)"
	q="$q || coalesce(status, '') || char(9) || replace(replace(coalesce(workspace_uris, ''), char(10), ''), char(13), '')"
	q="$q from conversation_summaries where parent_conversation_id = ''"
	q="$q and CAST(strftime('%s', last_modified_time) AS INTEGER) >= strftime('%s', 'now') - 604800"
	q="$q ORDER BY last_modified_time DESC LIMIT 100"
	sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null |
	while IFS="$tab" read -r modified id status workspaces; do
		case $id in *[!0-9a-fA-F-]*|'') continue ;; esac
		case $id in ????????-????-????-????-????????????) ;; *) continue ;; esac
		transcript="$HOME/.gemini/antigravity-cli/brain/$id/.system_generated/logs/transcript.jsonl"
		stamp=$(mtime "$transcript" 2>/dev/null) || stamp='0 0'
		printf '%s\t%s\t%s\t%s\t%s\n' "$modified" "$id" "$stamp" "$status" "$workspaces"
	done
fi
`

type agySummary struct {
	Status        string
	WorkspaceURIs string
	ParentID      string
	ModifiedAt    int64
	UserInputAt   int64
	NotFullyIdle  bool
	Killed        bool
}

type agyTranscript struct {
	Type      string
	Status    string
	CreatedAt string
	ToolNames []string
	Valid     bool
}

type openConversation struct {
	SessionID  string
	Summary    agySummary
	Transcript agyTranscript
	ModTime    int64
	Size       int64
	Elapsed    int64
	PID        int
}

type stoppedConversation struct {
	SessionID         string
	Status            string
	WorkspaceURIs     string
	ModTime           int64
	TranscriptModTime int64
	TranscriptSize    int64
}

// Collected is Antigravity CLI's part of one host's output.
type Collected struct {
	Ages          map[int]int64
	Open          []openConversation
	Conversations []stoppedConversation
	seenFormats   map[string]bool
	malformed     []ports.FormatObservation
}

func (c *Collected) AddRow(section, line string) {
	switch section {
	case agySectionOpen:
		if pid, age, ok := parseAgyAgeRow(line); ok {
			if c.Ages == nil {
				c.Ages = map[int]int64{}
			}
			c.Ages[pid] = age
			return
		}
		if row, ok := c.parseOpenRow(line); ok {
			c.Open = append(c.Open, row)
		} else if strings.TrimSpace(line) != "" {
			c.addFormat(ports.FormatMalformedRow, "agy/open: malformed row")
		}
	case agySectionConversations:
		if row, ok := c.parseStoppedRow(line); ok {
			c.Conversations = append(c.Conversations, row)
		} else if strings.TrimSpace(line) != "" {
			c.addFormat(ports.FormatMalformedRow, "agy/conversations: malformed row")
		}
	}
}

// AddFile is never called: no agy section declares files.
//
//coverage:exempt the parser calls AddFile only for a section that declares files, and none of agy's does
func (c *Collected) AddFile(string, string, []byte) {}

func (c *Collected) addFormat(kind, example string) {
	key := kind + "\x00" + example
	if c.seenFormats[key] {
		return
	}
	if c.seenFormats == nil {
		c.seenFormats = map[string]bool{}
	}
	c.seenFormats[key] = true
	c.malformed = append(c.malformed, ports.FormatObservation{Kind: kind, Example: example})
}

func parseAgyAgeRow(line string) (int, int64, bool) {
	parts := strings.Split(line, "\t")
	if len(parts) != 2 {
		return 0, 0, false
	}
	pid, err := strconv.Atoi(parts[0])
	age := parseAgyEtime(parts[1])
	return pid, age, err == nil && pid > 0 && age >= 0
}

func (c *Collected) parseOpenRow(line string) (openConversation, bool) {
	parts := strings.SplitN(line, "\t", 12)
	if len(parts) != 12 {
		return openConversation{}, false
	}
	pid, err := strconv.Atoi(parts[0])
	if err != nil || pid <= 0 || parseAgyEtime(parts[1]) < 0 || !validAgyConversationID.MatchString(parts[2]) {
		return openConversation{}, false
	}
	modTime, size, ok := parseAgyStamp(parts[3])
	if !ok {
		return openConversation{}, false
	}
	modified, ok := parseAgyOptionalNumber(parts[5])
	if !ok {
		return openConversation{}, false
	}
	userInput, ok := parseAgyOptionalNumber(parts[6])
	if !ok || (parts[7] != "" && !validAgyConversationID.MatchString(parts[7])) {
		return openConversation{}, false
	}
	notIdle, ok1 := parseAgyBool(parts[8])
	killed, ok2 := parseAgyBool(parts[9])
	if !ok1 || !ok2 {
		return openConversation{}, false
	}
	row := openConversation{
		PID: pid, Elapsed: parseAgyEtime(parts[1]), SessionID: parts[2], ModTime: modTime, Size: size,
		Summary: agySummary{
			Status: parts[4], ModifiedAt: modified, UserInputAt: userInput, ParentID: parts[7],
			NotFullyIdle: notIdle, Killed: killed, WorkspaceURIs: parts[10],
		},
		Transcript: c.parseTranscript(parts[11]),
	}
	if unknownAgySummaryStatus(row.Summary.Status) {
		c.addFormat(ports.FormatUnknownStatus, `agy/open summary status "`+row.Summary.Status+`"`)
	}
	return row, true
}

func (c *Collected) parseStoppedRow(line string) (stoppedConversation, bool) {
	parts := strings.SplitN(line, "\t", 5)
	if len(parts) != 5 || !validAgyConversationID.MatchString(parts[1]) {
		return stoppedConversation{}, false
	}
	modTime, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || modTime <= 0 {
		return stoppedConversation{}, false
	}
	transcriptModTime, transcriptSize, ok := parseAgyStamp(parts[2])
	if !ok {
		return stoppedConversation{}, false
	}
	row := stoppedConversation{
		SessionID: parts[1], ModTime: modTime, TranscriptModTime: transcriptModTime,
		TranscriptSize: transcriptSize, Status: parts[3], WorkspaceURIs: parts[4],
	}
	if unknownAgySummaryStatus(row.Status) {
		c.addFormat(ports.FormatUnknownStatus, `agy/conversations summary status "`+row.Status+`"`)
	}
	return row, true
}

func parseAgyStamp(field string) (int64, int64, bool) {
	parts := strings.Fields(field)
	if len(parts) != 2 {
		return 0, 0, false
	}
	modTime, err1 := strconv.ParseInt(parts[0], 10, 64)
	size, err2 := strconv.ParseInt(parts[1], 10, 64)
	return modTime, size, err1 == nil && err2 == nil && modTime >= 0 && size >= 0
}

func parseAgyOptionalNumber(field string) (int64, bool) {
	if field == "" {
		return 0, true
	}
	value, err := strconv.ParseInt(field, 10, 64)
	return value, err == nil && value >= 0
}

func parseAgyBool(field string) (bool, bool) {
	switch field {
	case "0":
		return false, true
	case "1":
		return true, true
	}
	return false, false
}

func parseAgyEtime(s string) int64 {
	s = strings.TrimSpace(s)
	var days int64
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, ok := agyNonNegative(d)
		if !ok {
			return -1
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return -1
	}
	var total int64
	for _, part := range parts {
		n, ok := agyNonNegative(part)
		if !ok {
			return -1
		}
		total = total*60 + n
	}
	return days*86400 + total
}

func agyNonNegative(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n >= 0 && !strings.HasPrefix(s, "+")
}

func (c *Collected) parseTranscript(line string) agyTranscript {
	if line == "" {
		return agyTranscript{}
	}
	var decoded struct {
		Type      string `json:"type"`
		Status    string `json:"status"`
		CreatedAt string `json:"created_at"`
		ToolCalls []struct {
			Name string `json:"name"`
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal([]byte(line), &decoded); err != nil {
		c.addFormat(ports.FormatMalformedRow, "agy/open transcript: malformed JSON")
		return agyTranscript{}
	}
	entry := agyTranscript{Type: decoded.Type, Status: decoded.Status, CreatedAt: decoded.CreatedAt, Valid: true}
	for _, call := range decoded.ToolCalls {
		entry.ToolNames = append(entry.ToolNames, call.Name)
	}
	if !agyKnownTranscriptTypes[entry.Type] {
		c.addFormat(ports.FormatUnknownEvent, `agy/open transcript type "`+entry.Type+`"`)
	}
	if !agyKnownTranscriptStatuses[entry.Status] {
		c.addFormat(ports.FormatUnknownStatus, `agy/open transcript status "`+entry.Status+`"`)
	}
	return entry
}

var agyKnownTranscriptTypes = map[string]bool{
	"GENERIC": true, "PLANNER_RESPONSE": true, "SYSTEM_MESSAGE": true,
	"USER_INPUT": true, "ERROR_MESSAGE": true, "CHECKPOINT": true,
}

var agyKnownTranscriptStatuses = map[string]bool{
	"DONE": true, "RUNNING": true, "ERROR": true, "CANCELED": true, "INVALID": true,
}

func unknownAgySummaryStatus(status string) bool {
	switch status {
	case "", "CASCADE_RUN_STATUS_UNSPECIFIED", "CASCADE_RUN_STATUS_IDLE", "CASCADE_RUN_STATUS_RUNNING",
		"CASCADE_RUN_STATUS_BUSY", "CASCADE_RUN_STATUS_CANCELING":
		return false
	}
	return true
}

// Prepared orders rows newest first without changing the part it is called on.
func (c *Collected) Prepared() ports.AgentCollection {
	p := &Collected{
		Ages: c.Ages, Open: append([]openConversation(nil), c.Open...),
		Conversations: append([]stoppedConversation(nil), c.Conversations...),
		seenFormats:   c.seenFormats, malformed: append([]ports.FormatObservation(nil), c.malformed...),
	}
	sort.SliceStable(p.Open, func(i, j int) bool { return p.Open[i].ModTime > p.Open[j].ModTime })
	sort.SliceStable(p.Conversations, func(i, j int) bool { return p.Conversations[i].ModTime > p.Conversations[j].ModTime })
	return p
}

// LiveSessions are the interactive agy processes. A process whose open files
// name no top-level conversation is still listed by pid while it starts.
func (c *Collected) LiveSessions(obs ports.HostObservation) []ports.Session {
	rowsByPID := map[int][]openConversation{}
	for _, row := range c.Open {
		if row.Summary.ParentID == "" {
			rowsByPID[row.PID] = append(rowsByPID[row.PID], row)
		}
	}
	var sessions []ports.Session
	for _, process := range obs.Processes {
		if !IsInteractiveAgy(process.Command, process.Executable, process.Args) {
			continue
		}
		rows := rowsByPID[process.PID]
		if len(rows) == 0 {
			sessions = append(sessions, agyProcessOnlySession(obs, process, c.Ages[process.PID]))
			continue
		}
		best := rows[0]
		for _, row := range rows[1:] {
			if row.ModTime > best.ModTime || row.ModTime == best.ModTime && row.SessionID < best.SessionID {
				best = row
			}
		}
		sessions = append(sessions, agySessionForOpen(obs, process, best))
	}
	return sessions
}

func agyProcessOnlySession(obs ports.HostObservation, process ports.Process, age int64) ports.Session {
	return ports.Session{
		CWD: obs.ProcessCWDs[process.PID], PID: process.PID, StartedAt: agyProcessStartedAt(obs.Now, age),
		Evidence: []domainagent.Evidence{
			{Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning},
			{Source: domainagent.SourceStateFile, Reading: domainagent.ReadingNoSession},
		},
	}
}

func agySessionForOpen(obs ports.HostObservation, process ports.Process, row openConversation) ports.Session {
	cwd := firstAgyWorkspace(row.Summary.WorkspaceURIs)
	if cwd == "" {
		cwd = obs.ProcessCWDs[process.PID]
	}
	return ports.Session{
		SessionID: row.SessionID, CWD: cwd, PID: process.PID,
		StartedAt: agyProcessStartedAt(obs.Now, row.Elapsed),
		Log:       agyLogVersion(row.ModTime, row.Size),
		Evidence: []domainagent.Evidence{
			{Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning},
			agyStateEvidence(row),
		},
	}
}

func agyProcessStartedAt(now, age int64) int64 {
	if age < 0 {
		return 0
	}
	return (now - age) * 1000
}

func agyLogVersion(modTime, size int64) *ports.LogVersion {
	if modTime == 0 && size == 0 {
		return nil
	}
	return &ports.LogVersion{ModTime: modTime, Size: size}
}

func agyStateEvidence(row openConversation) domainagent.Evidence {
	since := agyStateSince(row)
	if agyAskingQuestion(row.Transcript) {
		return domainagent.Evidence{
			Source: domainagent.SourceStateFile, Reading: domainagent.ReadingWaiting,
			WaitingFor: "a question from Antigravity CLI", WaitKind: "ask_question",
			Since: since, WaitStart: agyTranscriptMillis(row.Transcript.CreatedAt),
		}
	}
	if unknownAgySummaryStatus(row.Summary.Status) || unknownAgyTranscriptForState(row.Transcript) {
		return domainagent.Evidence{Source: domainagent.SourceStateFile, Reading: domainagent.ReadingUnrecognized, Since: since}
	}
	if agySummaryBusy(row.Summary) || agyTranscriptBusy(row.Transcript) {
		return domainagent.Evidence{Source: domainagent.SourceStateFile, Reading: domainagent.ReadingBusy, Since: since}
	}
	if row.Summary.Status == "CASCADE_RUN_STATUS_IDLE" || agyTranscriptTerminal(row.Transcript) {
		return domainagent.Evidence{Source: domainagent.SourceStateFile, Reading: domainagent.ReadingIdle, Since: since}
	}
	return domainagent.Evidence{Source: domainagent.SourceStateFile, Reading: domainagent.ReadingUnrecognized, Since: since}
}

func agyAskingQuestion(entry agyTranscript) bool {
	if !entry.Valid || entry.Type != "PLANNER_RESPONSE" || entry.Status != "DONE" {
		return false
	}
	for _, name := range entry.ToolNames {
		if name == "ask_question" {
			return true
		}
	}
	return false
}

func agySummaryBusy(summary agySummary) bool {
	if summary.NotFullyIdle {
		return true
	}
	switch summary.Status {
	case "CASCADE_RUN_STATUS_RUNNING", "CASCADE_RUN_STATUS_BUSY", "CASCADE_RUN_STATUS_CANCELING":
		return true
	}
	return false
}

func unknownAgyTranscriptForState(entry agyTranscript) bool {
	if !entry.Valid {
		return false
	}
	return !agyKnownTranscriptTypes[entry.Type] || !agyKnownTranscriptStatuses[entry.Status] || entry.Status == "INVALID"
}

func agyTranscriptBusy(entry agyTranscript) bool {
	if !entry.Valid {
		return false
	}
	return entry.Status == "RUNNING" || entry.Type == "USER_INPUT" || entry.Type == "SYSTEM_MESSAGE"
}

func agyTranscriptTerminal(entry agyTranscript) bool {
	if !entry.Valid {
		return false
	}
	switch entry.Status {
	case "DONE", "CANCELED", "ERROR":
		return true
	}
	return false
}

func agyStateSince(row openConversation) int64 {
	if at := agyTranscriptMillis(row.Transcript.CreatedAt); at > 0 {
		return at
	}
	if row.Summary.UserInputAt > 0 {
		return row.Summary.UserInputAt * 1000
	}
	return row.Summary.ModifiedAt * 1000
}

func agyTranscriptMillis(value string) int64 {
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return 0
	}
	return at.UnixMilli()
}

// StoppedSessions are the top-level conversations no live session handles.
func (c *Collected) StoppedSessions(_ ports.HostObservation, live []ports.Session) []ports.StoppedSession {
	liveSessions := map[string]bool{}
	claimedLogs := map[string]int{}
	for _, session := range live {
		if session.SessionID != "" {
			liveSessions[session.SessionID] = true
		} else if session.PID > 0 && session.CWD != "" {
			claimedLogs[session.CWD]++
		}
	}
	seen := map[string]bool{}
	var stopped []ports.StoppedSession
	for _, row := range c.Conversations {
		if liveSessions[row.SessionID] || seen[row.SessionID] {
			continue
		}
		seen[row.SessionID] = true
		cwd := firstAgyWorkspace(row.WorkspaceURIs)
		if claimedLogs[cwd] > 0 {
			claimedLogs[cwd]--
			continue
		}
		stopped = append(stopped, ports.StoppedSession{SessionID: row.SessionID, CWD: cwd, ModTime: row.ModTime})
	}
	return stopped
}

func (c *Collected) LogVersionFor(sessionID string, current *ports.LogVersion) *ports.LogVersion {
	if current != nil {
		return current
	}
	for _, row := range c.Conversations {
		if row.SessionID == sessionID {
			return agyLogVersion(row.TranscriptModTime, row.TranscriptSize)
		}
	}
	return nil
}

func (c *Collected) InspectFormats(ports.HostObservation) ports.FormatFacts {
	return ports.FormatFacts{Observations: append([]ports.FormatObservation(nil), c.malformed...)}
}
