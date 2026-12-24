package agy

import (
	"encoding/json"
	"net/url"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// Antigravity CLI tasks (issue #588). An interactive agy process's
// conversation is the presence lock or per-conversation database it holds
// open under ~/.gemini/antigravity-cli. conversation_summaries.db carries
// the vendor run status and workspace URIs; the transcript's last step says
// whether user input or a model step is still being acted on. Checked only
// against read-only real data shapes and one harmless `agy -p` probe.

const (
	agySectionOpen          = "open"
	agySectionConversations = "conversations"
)

const (
	agyTranscriptDone                = "DONE"
	agyTranscriptTruncated           = "#truncated"
	agyTranscriptTypeUserInput       = "USER_INPUT"
	agyTranscriptTypePlannerResponse = "PLANNER_RESPONSE"
	agyTranscriptStatusError         = "ERROR"
	agyMetadataInvalid               = "__agy_invalid__"
	agySummaryStatusIdle             = "CASCADE_RUN_STATUS_IDLE"
	agySummaryStatusBusy             = "CASCADE_RUN_STATUS_BUSY"
	agySummaryStatusRunning          = "CASCADE_RUN_STATUS_RUNNING"
	agySummaryStatusCanceling        = "CASCADE_RUN_STATUS_CANCELING"
)

func (Driver) Sections() []ports.CollectSection {
	return agySectionsForSpellings(agySummaryCacheSpellings())
}

func agySectionsForSpellings(spellings []string) []ports.CollectSection {
	return []ports.CollectSection{
		{Name: agySectionOpen, Stage: ports.StageLive, Script: agyOpenScript},
		{Name: agySectionConversations, Stage: ports.StageStopped, Script: agyConversationsScriptWithSpellings(spellings)},
	}
}

func (Driver) ProcessHints() []string { return []string{AgentID} }

func (Driver) NewCollection() ports.AgentCollection {
	return &Collected{summaryCacheSpellings: agySummaryCacheSpellings()}
}

// collectionDriver is the registered collection adapter. hostlink composes
// scripts synchronously at startup but parses their output later beside other
// work, so the mutable cachedir test seam cannot be consulted again in
// NewCollection without racing a later substitution. Sections therefore
// captures the spellings it embedded; every parsed collection reuses exactly
// those immutable spellings. Driver itself remains stateless for direct,
// synchronous use.
type collectionDriver struct {
	summaryCacheSpellings atomic.Pointer[[]string]
}

func newCollectionDriver() *collectionDriver { return &collectionDriver{} }

func (d *collectionDriver) Sections() []ports.CollectSection {
	spellings := slices.Clone(agySummaryCacheSpellings())
	d.summaryCacheSpellings.Store(&spellings)
	return agySectionsForSpellings(spellings)
}

func (d *collectionDriver) NewCollection() ports.AgentCollection {
	var spellings []string
	if captured := d.summaryCacheSpellings.Load(); captured != nil {
		spellings = slices.Clone(*captured)
	}
	return &Collected{summaryCacheSpellings: spellings}
}

func (d *collectionDriver) ProcessHints() []string { return (Driver{}).ProcessHints() }

func (d *collectionDriver) StateNote(input ports.StateNoteInput) string {
	return (Driver{}).StateNote(input)
}

func (Driver) StateNote(input ports.StateNoteInput) string {
	switch input.State {
	case domainagent.StateRun:
		return "Antigravity CLI has no conversation of its own yet: it is starting up or waiting for its first instruction."
	case domainagent.StateWait:
		return "Antigravity CLI is waiting for an answer to its ask_question tool."
	case domainagent.StateUnknown:
		return "Antigravity CLI's summary database does not say whether a turn is in progress, " +
			"and the end of its transcript does not say either."
	}
	return ""
}

// agyOpenScript prints one row per top-level conversation file an agy
// process holds open:
//
//	<pid>\t<conversation ID>\t<mtime> <size>\t<status>\t<modified>
//	\t<parent ID>\t<not idle>\t<killed>\t<workspace JSON>
//	\t<last transcript line>
//
// The ID is restricted to the UUID shape in the shell before entering SQL;
// sqlite3 reads the summaries database read-only with stdin closed. Scalar
// metadata containing tab or CR/LF is the fixed invalid sentinel instead of
// being concatenated into a trusted value; valid workspace JSON is normalized
// and invalid workspace JSON uses the same sentinel. The transcript line is
// bounded, stripped of control bytes and decoded as JSON
// in Go; it is never executed or interpreted by the shell. A final record over
// 64 KiB is not cut inside its JSON: the fixed #truncated sentinel makes the
// session unknown instead.
const agyOpenScript = `agy_state=/.gemini/antigravity-cli
agy_home=$(cd -P "$HOME" 2>/dev/null && pwd -P)
[ -n "$agy_home" ] || agy_home=$HOME
agy_home_printable=$(printf '%s' "$agy_home" | od -An -v -tx1 2>/dev/null | tr -d '[:space:]' |
	awk -v hexdigits=0123456789abcdef '{ for (i = 1; i + 1 <= length($0); i += 2) {
		hi = index(hexdigits, tolower(substr($0, i, 1))) - 1
		lo = index(hexdigits, tolower(substr($0, i + 1, 1))) - 1
		if (hi < 0 || lo < 0) exit 1
		n = hi * 16 + lo
		if (n == 92) printf "\\\\"
		else if (n < 32 || n == 127 || n >= 128) printf "\\x" substr($0, i, 2)
		else printf "%c", n
	} }')
[ -n "$agy_home_printable" ] || agy_home_printable=$agy_home
db="$agy_home$agy_state/conversation_summaries.db"
tab=$(printf '\t')
agy_pids=$(ps -U "$uid" -o pid=,command= 2>/dev/null |
	awk '
		{ line = $0; pid = $1; sub(/^[ ]*[0-9]+[ ]+/, "", line) }
		pid ~ /^[0-9]+$/ && line ~ /(^|\/)agy(-[^[:space:]]*)?([[:space:]]|$)/ { print pid }')
if [ -n "$agy_pids" ]; then
	if [ "$(uname -s 2>/dev/null)" != Darwin ] && [ -d /proc/$$/fd ]; then
		for pid in $agy_pids; do for fd in "/proc/$pid/fd"/*; do
			p=$(readlink "$fd" 2>/dev/null) && p=$(exe_value_safe "$p") || continue
			printf '%s\t%s\n' "$pid" "$p"
		done; done
	else
		agy_csv=$(printf '%s\n' "$agy_pids" | awk '{ if (s != "") s = s ","; s = s $1 } END { print s }')
		[ -z "$agy_csv" ] || lsof -n -P -p "$agy_csv" -Fpn 2>/dev/null | lsof_names_without_controls | awk '
			/^p[0-9]+$/ { pid = substr($0, 2); next }
			/^n/ && pid != "" { printf "%s\t%s\n", pid, substr($0, 2) }'
	fi | while IFS="$tab" read -r pid p; do
		parent=${p%/*}
		case $parent:$p in
			"$agy_home$agy_state/presence":*.lock|"$agy_home_printable$agy_state/presence":*.lock) ;;
			"$agy_home$agy_state/conversations":*.db|"$agy_home_printable$agy_state/conversations":*.db) ;;
			*) continue
		esac
		id=${p##*/}; id=${id%.lock}; id=${id%.db}
		case $id in *[!0-9a-fA-F-]*|'') continue ;; esac
		case $id in ????????-????-????-????-????????????) ;; *) continue ;; esac
		transcript="$agy_home$agy_state/brain/$id/.system_generated/logs/transcript.jsonl"
		if t=$(mtime "$transcript" 2>/dev/null); then :; else t='0 0'; fi
		meta="$tab$tab${tab}0${tab}0$tab"
		if [ -f "$db" ]; then
			sql_guard() {
				printf 'case when instr(%s, char(10)) > 0 or instr(%s, char(13)) > 0' "$1" "$1"
				printf ' or instr(%s, char(9)) > 0 then %s else %s end' "$1" "'__agy_invalid__'" "$1"
			}
			sql_json_guard() {
				printf 'case when %s = %s then %s' "$1" "''" "''"
				printf ' when json_valid(%s) then json(%s)' "$1" "$1"
				printf ' else %s end' "'__agy_invalid__'"
			}
			q="select $(sql_guard "coalesce(status, '')") || char(9)"
			q="$q || $(sql_guard "coalesce(strftime('%s', last_modified_time), '')") || char(9)"
			q="$q || $(sql_guard "coalesce(parent_conversation_id, '')") || char(9)"
			q="$q || $(sql_guard "coalesce(not_fully_idle, 0)") || char(9) || $(sql_guard "coalesce(killed, 0)") || char(9)"
			q="$q || $(sql_json_guard "coalesce(workspace_uris, '')")"
			q="$q from conversation_summaries where conversation_id = '$id' limit 1"
			row=$(sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null | head -n 1); [ -z "$row" ] || meta=$row
		fi
		transcript_size=${t##* }
		agy_tail_skip=0
		[ "$transcript_size" -le 1048576 ] 2>/dev/null || agy_tail_skip=1
		last=$(tail -c 1048576 "$transcript" 2>/dev/null |
			awk -v skipfirst="$agy_tail_skip" '
				NR == 1 && skipfirst { next }
				$0 != "" { last = $0; seen = 1 }
				END {
					if (!seen && skipfirst) printf "#truncated"
					else if (length(last) > 65536) printf "#truncated"
					else if (seen) printf "%s", last
				}' |
			tr -d '[:cntrl:]')
		printf '%s\t%s\t%s\t%s\t%s\n' "$pid" "$id" "$t" "$meta" "$last"
	done
fi
`

func agyConversationsScript() string {
	return agyConversationsScriptWithSpellings(agySummaryCacheSpellings())
}

func agyConversationsScriptWithSpellings(spellings []string) string {
	shape := agySummarySQLShapeForSpellings(spellings)
	return strings.Replace(agyConversationsScriptTemplate, "{{AGY_SUMMARY_SHAPE_SQL}}", agyShellQuote(shape), 1)
}

func agySummaryURIPrefixes(base string) []string {
	return agySummaryURIPrefixesForSpellings(agySummaryPathSpellings(base))
}

func agySummaryURIPrefixesForSpellings(spellings []string) []string {
	var prefixes []string
	for _, spelling := range spellings {
		slashBase := pathpkg.Clean(filepath.ToSlash(spelling))
		wantPath := pathpkg.Join(slashBase, agySummaryTempDirPrefix+"0", "cwd")
		rawBaseURI := "file://" + slashBase
		encodedBaseURI := (&url.URL{Scheme: agyFileURIScheme, Path: slashBase}).String()
		for _, baseURI := range []string{
			rawBaseURI,
			strings.Replace(rawBaseURI, "file://", "file://localhost", 1),
			encodedBaseURI,
			strings.Replace(encodedBaseURI, "file://", "file://localhost", 1),
		} {
			prefix := strings.TrimSuffix(baseURI, "/") + "/" + agySummaryTempDirPrefix
			if slices.Contains(prefixes, prefix) || !validAgySummaryURIPrefix(prefix, wantPath) {
				continue
			}
			prefixes = append(prefixes, prefix)
		}
	}
	return prefixes
}

// agySummaryPathSpellings returns the cache spelling panemux passes to the
// runner and the physical spelling a process can observe after the kernel
// resolves symlinks in its cwd. The result is only compared as text in the SQL
// prefilter, never used for filesystem access.
func agySummaryPathSpellings(base string) []string {
	spellings := []string{base}
	if resolved := resolveAgySummaryPath(base); resolved != "" && !slices.Contains(spellings, resolved) {
		spellings = append(spellings, resolved)
	}
	return spellings
}

func resolveAgySummaryPath(base string) string {
	if !filepath.IsAbs(base) {
		return ""
	}
	cleanBase := filepath.Clean(base)
	resolved := cleanBase
	if direct, err := filepath.EvalSymlinks(cleanBase); err == nil {
		resolved = direct
	} else {
		for candidate := filepath.Dir(cleanBase); ; candidate = filepath.Dir(candidate) {
			if resolvedCandidate, err := filepath.EvalSymlinks(candidate); err == nil {
				if suffix, relErr := filepath.Rel(candidate, cleanBase); relErr == nil {
					resolved = filepath.Join(resolvedCandidate, suffix)
				}
				break
			}
			//coverage:exempt the filesystem root exists on every supported host, so the walk never reaches it unresolved
			if parent := filepath.Dir(candidate); parent == candidate {
				break
			}
		}
	}
	resolved = pathpkg.Clean(filepath.ToSlash(resolved))
	if resolved == pathpkg.Clean(filepath.ToSlash(cleanBase)) {
		return ""
	}
	return resolved
}

func validAgySummaryURIPrefix(prefix, wantPath string) bool {
	uri, err := url.Parse(prefix + "0/cwd")
	return err == nil && uri.Scheme == agyFileURIScheme && (uri.Host == "" || uri.Host == agyLocalhostURIHost) &&
		uri.Opaque == "" && uri.User == nil && uri.RawQuery == "" && !uri.ForceQuery && uri.Fragment == "" &&
		uri.Path == wantPath && agySummaryWorkspacePath(uri.Path)
}

func agySQLStringLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func agyShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func agySummarySQLShape(base string) string {
	return agySummarySQLShapeForSpellings(agySummaryPathSpellings(base))
}

func agySummarySQLShapeForSpellings(spellings []string) string {
	var clauses []string
	for _, prefix := range agySummaryURIPrefixesForSpellings(spellings) {
		literal := agySQLStringLiteral(prefix)
		clauses = append(clauses,
			"(substr(value, 1, length("+literal+")) = "+literal+
				" and substr(value, length(value)-3, 4) = '/cwd'"+
				" and length(value) - length("+literal+") - 4 > 0"+
				" and trim(substr(value, length("+literal+") + 1,"+
				" length(value) - length("+literal+") - 4), '0123456789') = '')",
		)
	}
	if len(clauses) == 0 {
		return "0"
	}
	return "(" + strings.Join(clauses, " or ") + ")"
}

// agyConversationsScriptTemplate prints
// "<summary mtime>\t<conversation ID>\t<transcript mtime> <size>\t<workspace JSON>"
// for top-level conversations modified in the last seven days, newest first,
// at most 100 of them after conversations consisting only of panemux summary
// workspace URIs below the cache location used by the local runner are
// excluded. Go validates that location once when composing the script, quotes
// the resulting SQL expression as shell data, and checks both raw and standard
// percent-encoded file URI spellings. Any spelling Go would not itself hide is
// left in the SQL result. IDs are validated in the shell before they name
// transcript files, and again in Go.
const agyConversationsScriptTemplate = `agy_state=/.gemini/antigravity-cli
agy_home=$(cd -P "$HOME" 2>/dev/null && pwd -P)
[ -n "$agy_home" ] || agy_home=$HOME
db="$agy_home$agy_state/conversation_summaries.db"
tab=$(printf '\t')
agy_summary_shape_sql={{AGY_SUMMARY_SHAPE_SQL}}
if [ -f "$db" ]; then
	agy_sql_summary_uri_shape() {
cat <<SQL
$agy_summary_shape_sql
SQL
	}
	sql_json_guard() {
		printf 'case when %s = %s then %s' "$1" "''" "''"
		printf ' when json_valid(%s) then json(%s)' "$1" "$1"
		printf ' else %s end' "'__agy_invalid__'"
	}
	q="with rows as (select coalesce(strftime('%s', last_modified_time), '') as modified,"
	q="$q conversation_id, parent_conversation_id, last_modified_time,"
	q="$q case when json_valid(coalesce(workspace_uris, '')) then"
	q="$q case when json_type(workspace_uris) = 'array' then 1 else 0 end else 0 end as workspace_is_array,"
	q="$q case when json_valid(coalesce(workspace_uris, '')) then"
	q="$q case when json_type(workspace_uris) = 'array'"
	q="$q then json_array_length(workspace_uris) else 0 end else 0 end as workspace_count,"
	q="$q case when json_valid(coalesce(workspace_uris, '')) then"
	q="$q case when json_type(workspace_uris) = 'array'"
	q="$q then workspace_uris else '[]' end else '[]' end as workspace_array,"
	q="$q $(sql_json_guard "coalesce(workspace_uris, '')") as workspaces from conversation_summaries)"
	q="$q select modified || char(9) || conversation_id || char(9) || workspaces from rows"
	q="$q where parent_conversation_id = ''"
	q="$q and CAST(strftime('%s', last_modified_time) AS INTEGER) >= strftime('%s', 'now') - 604800"
	q="$q and (workspace_is_array = 0 or workspace_count = 0 or exists ("
	q="$q select 1 from json_each(workspace_array) where type != 'text' or not ($(agy_sql_summary_uri_shape))"
	q="$q ))"
	q="$q ORDER BY CAST(strftime('%s', last_modified_time) AS INTEGER) DESC LIMIT 100"
	sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null |
	while IFS="$tab" read -r modified id workspaces; do
		case $id in *[!0-9a-fA-F-]*|'') continue ;; esac
		case $id in ????????-????-????-????-????????????) ;; *) continue ;; esac
		transcript="$agy_home$agy_state/brain/$id/.system_generated/logs/transcript.jsonl"
		if stamp=$(mtime "$transcript" 2>/dev/null); then :; else stamp='0 0'; fi
		printf '%s\t%s\t%s\t%s\n' "$modified" "$id" "$stamp" "$workspaces"
	done
fi
`

type agySummary struct {
	Status, WorkspaceURIs, ParentID string
	ModifiedAt                      int64
	NotFullyIdle, Killed            bool
}

type agyTranscript struct {
	Type, Status, CreatedAt string
	ToolNames               []string
	Valid, Malformed        bool
}

type openConversation struct {
	SessionID     string
	Summary       agySummary
	Transcript    agyTranscript
	ModTime, Size int64
	PID           int
	Malformed     bool
}

type stoppedConversation struct {
	SessionID, WorkspaceURIs                   string
	ModTime, TranscriptModTime, TranscriptSize int64
}

// Collected is Antigravity CLI's part of one host's output.
type Collected struct {
	Open                  []openConversation
	Conversations         []stoppedConversation
	summaryCacheSpellings []string
	seenFormats           map[string]bool
	malformed             []ports.FormatObservation
}

func (c *Collected) AddRow(section, line string) {
	malformed := ""
	switch section {
	case agySectionOpen:
		if row, ok := c.parseOpenRow(line); ok {
			c.Open = append(c.Open, row)
			return
		}
		malformed = "agy/open: malformed row"
	case agySectionConversations:
		if row, ok := c.parseStoppedRow(line); ok {
			c.Conversations = append(c.Conversations, row)
			return
		}
		malformed = "agy/conversations: malformed row"
	}
	if malformed != "" && strings.TrimSpace(line) != "" {
		c.addFormat(ports.FormatMalformedRow, malformed)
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

func (c *Collected) parseOpenRow(line string) (openConversation, bool) {
	parts := strings.Split(line, "\t")
	if len(parts) != 10 {
		if len(parts) >= 2 {
			if pid, err := strconv.Atoi(parts[0]); err == nil && pid > 0 && validAgyConversationID.MatchString(parts[1]) {
				c.addFormat(ports.FormatMalformedRow, "agy/open: malformed row")
				return openConversation{PID: pid, SessionID: parts[1], Malformed: true}, true
			}
		}
		return openConversation{}, false
	}
	pid, err := strconv.Atoi(parts[0])
	if err != nil || pid <= 0 || !validAgyConversationID.MatchString(parts[1]) {
		return openConversation{}, false
	}
	invalidMetadata := false
	for index := 3; index <= 8; index++ {
		if parts[index] == agyMetadataInvalid {
			invalidMetadata = true
			parts[index] = ""
		}
	}
	modTime, size, stampOK := parseAgyStamp(parts[2])
	modified, modifiedOK := parseAgyOptionalNumber(parts[4])
	notIdle, notIdleOK := parseAgyBool(parts[6])
	killed, killedOK := parseAgyBool(parts[7])
	parent := parts[5]
	parentOK := parent == "" || validAgyConversationID.MatchString(parent)
	malformed := invalidMetadata || !stampOK || !modifiedOK || !notIdleOK || !killedOK || !parentOK
	if malformed {
		c.addFormat(ports.FormatMalformedRow, "agy/open: malformed row")
		parent = ""
	}

	row := openConversation{
		PID: pid, SessionID: parts[1], ModTime: modTime, Size: size, Malformed: malformed,
		Summary: agySummary{
			Status: parts[3], ModifiedAt: modified, ParentID: parent,
			NotFullyIdle: notIdle, Killed: killed, WorkspaceURIs: parts[8],
		},
		Transcript: c.parseTranscript(parts[9]),
	}

	if unknownAgySummaryStatus(row.Summary.Status) {
		c.addFormat(ports.FormatUnknownStatus, `agy/open summary status "`+row.Summary.Status+`"`)
	}
	return row, true
}

func (c *Collected) parseStoppedRow(line string) (stoppedConversation, bool) {
	parts := strings.Split(line, "\t")
	if len(parts) != 4 {
		return stoppedConversation{}, false
	}
	modTime, err := strconv.ParseInt(parts[0], 10, 64)
	transcriptModTime, transcriptSize, stampOK := parseAgyStamp(parts[2])
	if err != nil || modTime <= 0 || !stampOK || !validAgyConversationID.MatchString(parts[1]) {
		return stoppedConversation{}, false
	}
	workspaceURIs := parts[3]
	if workspaceURIs == agyMetadataInvalid {
		c.addFormat(ports.FormatMalformedRow, "agy/conversations: malformed row")
		workspaceURIs = ""
	}
	row := stoppedConversation{
		SessionID: parts[1], ModTime: modTime, TranscriptModTime: transcriptModTime,
		TranscriptSize: transcriptSize, WorkspaceURIs: workspaceURIs,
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
	return field == "1", field == "0" || field == "1"
}

func (c *Collected) parseTranscript(line string) agyTranscript {
	if line == "" {
		return agyTranscript{}
	}
	if line == agyTranscriptTruncated {
		c.addFormat(ports.FormatMalformedRow, "agy/open transcript: over 64 KiB")
		return agyTranscript{Malformed: true}
	}
	var wire struct {
		Type      string `json:"type"`
		Status    string `json:"status"`
		CreatedAt string `json:"created_at"`
		ToolCalls []struct {
			Name string `json:"name"`
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal([]byte(line), &wire); err != nil {
		c.addFormat(ports.FormatMalformedRow, "agy/open transcript: malformed JSON")
		return agyTranscript{Malformed: true}
	}
	entry := agyTranscript{Type: wire.Type, Status: wire.Status, CreatedAt: wire.CreatedAt, Valid: true}
	for _, call := range wire.ToolCalls {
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
	"GENERIC": true, agyTranscriptTypePlannerResponse: true, "SYSTEM_MESSAGE": true,
	agyTranscriptTypeUserInput: true, "ERROR_MESSAGE": true, "CHECKPOINT": true,
}
var agyKnownTranscriptStatuses = map[string]bool{
	agyTranscriptDone: true, "RUNNING": true, agyTranscriptStatusError: true, "CANCELED": true, "INVALID": true,
}

func unknownAgySummaryStatus(status string) bool {
	switch status {
	case "", "CASCADE_RUN_STATUS_UNSPECIFIED", agySummaryStatusIdle, agySummaryStatusRunning,
		agySummaryStatusBusy, agySummaryStatusCanceling:
		return false
	}
	return true
}

// Prepared has no ordering to do: the stopped query is already newest first.
func (c *Collected) Prepared() ports.AgentCollection { return c }

// openSessionsByPID keeps the newest row of each top-level conversation a
// process holds open; duplicate lock and database rows of one conversation
// are not ambiguity.
func (c *Collected) openSessionsByPID() map[int]map[string]openConversation {
	rowsByPID := map[int]map[string]openConversation{}
	for _, row := range c.Open {
		if row.Summary.ParentID != "" {
			continue
		}
		if rowsByPID[row.PID] == nil {
			rowsByPID[row.PID] = map[string]openConversation{}
		}
		if current, ok := rowsByPID[row.PID][row.SessionID]; !ok || row.ModTime > current.ModTime {
			rowsByPID[row.PID][row.SessionID] = row
		}
	}
	return rowsByPID
}

// LiveSessions are the interactive agy processes. A process whose open files
// name no top-level conversation is still listed by pid while it starts;
// different open conversations of one process are ambiguous, never a newest
// guess.
func (c *Collected) LiveSessions(obs ports.HostObservation) []ports.Session {
	rowsByPID := c.openSessionsByPID()
	var sessions []ports.Session
	for _, process := range obs.Processes {
		if !IsInteractiveAgy(process.Command, process.Executable, process.Args) {
			continue
		}
		rows := rowsByPID[process.PID]
		if len(rows) == 0 {
			sessions = append(sessions, agySessionWithoutConversation(obs, process, domainagent.ReadingNoSession))
			continue
		}
		if len(rows) != 1 {
			sessions = append(sessions, agySessionWithoutConversation(obs, process, domainagent.ReadingUnrecognized))
			continue
		}
		for _, row := range rows {
			sessions = append(sessions, agySessionForOpen(obs, process, row))
		}
	}
	return sessions
}

func agySessionWithoutConversation(
	obs ports.HostObservation, process ports.Process, reading domainagent.Reading,
) ports.Session {
	return ports.Session{
		CWD: obs.ProcessCWDs[process.PID], PID: process.PID,
		Evidence: []domainagent.Evidence{
			{Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning},
			{Source: domainagent.SourceStateFile, Reading: reading},
		},
	}
}

func agySessionForOpen(obs ports.HostObservation, process ports.Process, row openConversation) ports.Session {
	cwd := firstAgyWorkspace(row.Summary.WorkspaceURIs)
	if cwd == "" {
		cwd = obs.ProcessCWDs[process.PID]
	}
	return ports.Session{
		SessionID: row.SessionID, CWD: cwd, PID: process.PID, Log: agyLogVersion(row.ModTime, row.Size),
		Evidence: []domainagent.Evidence{
			{Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning}, agyStateEvidence(row),
		},
	}
}

var agySummaryTempDirName = regexp.MustCompile(`^` + regexp.QuoteMeta(agySummaryTempDirPrefix) + `[0-9]+$`)

// agySummaryWorkspaceOnly reports whether every workspace is exactly the
// private cwd of a panemux summary run below the cache location panemux itself
// uses (including that location's symlink-resolved spelling). The judgment uses
// only the path, never conversation content. Because hidden rows never supply
// pane metadata, the pane-workdir allowlist does not apply to the exact cache
// location; the same shape anywhere else remains a visible user conversation.
func agySummaryWorkspaceOnly(workspaceURIs string, cacheSpellings []string) bool {
	var uris []string
	if json.Unmarshal([]byte(workspaceURIs), &uris) != nil || len(uris) == 0 {
		return false
	}
	for _, raw := range uris {
		uri, err := url.Parse(raw)
		validURI := err == nil && uri.Scheme == agyFileURIScheme &&
			(uri.Host == "" || uri.Host == agyLocalhostURIHost) &&
			uri.Opaque == "" && uri.User == nil && uri.RawQuery == "" && !uri.ForceQuery && uri.Fragment == ""
		if !validURI {
			return false
		}

		if !agySummaryWorkspaceBelowCache(uri.Path, cacheSpellings) {
			return false
		}
	}
	return true
}

func agySummaryCacheSpellings() []string {
	base, err := agySummaryBaseDir()
	if err != nil {
		return nil
	}
	return agySummaryPathSpellings(base)
}

func agySummaryWorkspaceBelowCache(path string, cacheSpellings []string) bool {
	clean := pathpkg.Clean(path)
	for _, spelling := range cacheSpellings {
		base := strings.TrimSuffix(pathpkg.Clean(filepath.ToSlash(spelling)), "/")
		rest, found := strings.CutPrefix(clean, base+"/")
		if !found {
			continue
		}
		parts := strings.Split(rest, "/")
		if len(parts) == 2 && agySummaryTempDirName.MatchString(parts[0]) && parts[1] == "cwd" {
			return true
		}
	}
	return false
}

func agySummaryWorkspacePath(path string) bool {
	clean := pathpkg.Clean(path)
	return pathpkg.Base(clean) == "cwd" && agySummaryTempDirName.MatchString(pathpkg.Base(pathpkg.Dir(clean)))
}

func firstAgyWorkspace(workspaceURIs string) string {
	if paths := agyWorkspacePaths(workspaceURIs); len(paths) > 0 {
		return paths[0]
	}
	return ""
}

func agyLogVersion(modTime, size int64) *ports.LogVersion {
	if modTime == 0 && size == 0 {
		return nil
	}
	return &ports.LogVersion{ModTime: modTime, Size: size}
}

func agyStateEvidence(row openConversation) domainagent.Evidence {
	since := agyStateSince(row)
	entry := row.Transcript
	evidence := domainagent.Evidence{Source: domainagent.SourceStateFile, Since: since}
	unknownTranscript := entry.Valid && (!agyKnownTranscriptTypes[entry.Type] ||
		!agyKnownTranscriptStatuses[entry.Status] || entry.Status == "INVALID")
	if row.Malformed || entry.Malformed || unknownAgySummaryStatus(row.Summary.Status) || unknownTranscript {
		evidence.Reading = domainagent.ReadingUnrecognized
		return evidence
	}
	plannerDone := entry.Valid && entry.Type == agyTranscriptTypePlannerResponse &&
		entry.Status == agyTranscriptDone
	if plannerDone && slices.Contains(entry.ToolNames, "ask_question") {
		if waitStart := agyTranscriptMillis(entry.CreatedAt); waitStart > 0 {
			evidence.Reading, evidence.WaitingFor = domainagent.ReadingWaiting, "a question from Antigravity CLI"
			evidence.WaitKind, evidence.WaitStart = "ask_question", waitStart
			return evidence
		}
		evidence.Reading = domainagent.ReadingUnrecognized
		return evidence
	}
	busyTranscript := entry.Valid && (entry.Status == "RUNNING" ||
		entry.Type == agyTranscriptTypeUserInput && entry.Status == agyTranscriptDone ||
		plannerDone && len(entry.ToolNames) > 0)
	// Only endings real transcripts show are idle: a final planner answer
	// without another tool call, a terminal system message, and canceled or
	// error steps. A GENERIC step that is done can be one tool result in a
	// turn that continues, so it is not read as idle by itself.
	terminalTranscript := entry.Valid && (entry.Status == "CANCELED" || entry.Status == agyTranscriptStatusError ||
		entry.Status == agyTranscriptDone && (entry.Type == "SYSTEM_MESSAGE" || plannerDone && len(entry.ToolNames) == 0))
	switch {
	case row.Summary.NotFullyIdle || row.Summary.Status == agySummaryStatusRunning ||
		row.Summary.Status == agySummaryStatusBusy || row.Summary.Status == agySummaryStatusCanceling ||
		busyTranscript:
		evidence.Reading = domainagent.ReadingBusy
	case row.Summary.Killed || row.Summary.Status == agySummaryStatusIdle || terminalTranscript:
		evidence.Reading = domainagent.ReadingIdle
	default:
		evidence.Reading = domainagent.ReadingUnrecognized
	}
	return evidence
}

func agyStateSince(row openConversation) int64 {
	if at := agyTranscriptMillis(row.Transcript.CreatedAt); at > 0 {
		return at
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
	openSessions := c.openSessionsByPID()
	liveSessions := map[string]bool{}
	claimedLogs := map[string]int{}
	for _, session := range live {
		if session.SessionID != "" {
			liveSessions[session.SessionID] = true
		} else if session.PID > 0 {
			for sessionID := range openSessions[session.PID] {
				liveSessions[sessionID] = true
			}
			if session.CWD != "" && len(openSessions[session.PID]) == 0 {
				claimedLogs[session.CWD]++
			}
		}
	}
	seen := map[string]bool{}
	var stopped []ports.StoppedSession
	for _, row := range c.Conversations {
		if agySummaryWorkspaceOnly(row.WorkspaceURIs, c.summaryCacheSpellings) {
			continue
		}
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
	if sessionID == "" || current != nil {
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
