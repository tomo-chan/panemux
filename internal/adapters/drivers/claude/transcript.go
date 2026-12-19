package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"panemux/internal/ports"
)

// Reading a task's conversation log for its summary (issue #258).
//
// Claude Code's conversation log (~/.claude/projects/*/<session>.jsonl) is
// not a published format, and the Agent Board's rule is not to make a private
// log format part of a contract. So the log is read as little as possible:
// each line is a JSON object, and only the text of the user's and the
// assistant's messages (`type` "user"/"assistant", `message.content` as a
// string or as "text" blocks) is kept. Tool calls, tool results, thinking and
// attachments — which carry file contents, command output and credentials —
// are never read. A log in which nothing is understood is not summarized: it
// is reported as unreadable, never passed on as raw text. See
// docs/decisions/tasks.md.

// transcriptScriptTemplate prints one conversation log: a header with the
// log's size, then the whole log when it is at most the head and tail
// together, else its first ports.TranscriptHeadBytes and its last
// ports.TranscriptTailBytes, then "::end". A missing log prints
// "::panemux-transcript none". When the session has a log in more than one
// project directory, the one read is chosen exactly as collectScript orders
// them — "<mtime> <size> <path>" through `sort -rn`, first line wins — so it
// is the log whose version the collection keys the summary on
// (withLogVersions), same-second ties included. It is a fixed script run
// with `sh -s`, like collectScript; the only value in it is a session ID
// that passed validClaudeSessionID and is single-quoted.
const transcriptScriptTemplate = `set -u
LC_ALL=C
export LC_ALL
sid='{{SESSION_ID}}'
if stat -c %Y / >/dev/null 2>&1; then
	mtime() { stat -c '%Y %s' "$1"; }
else
	mtime() { stat -f '%m %z' "$1"; }
fi
best=$(for p in "$HOME"/.claude/projects/*/"$sid.jsonl"; do
	[ -f "$p" ] || continue
	t=$(mtime "$p" 2>/dev/null) && echo "$t $p"
done | sort -rn | head -n 1)
best=${best#* }
best=${best#* }
if [ -z "$best" ]; then
	echo '::panemux-transcript none'
	exit 0
fi
size=$(wc -c <"$best" | tr -d ' ')
echo "::panemux-transcript v1 $size"
if [ "$size" -le {{WHOLE}} ]; then
	head -c "$size" "$best"
else
	head -c {{HEAD}} "$best"
	tail -c {{TAIL}} "$best"
fi
echo
echo '::end'
exit 0
`

func buildTranscriptScript(sessionID string) (string, error) {
	if !validClaudeSessionID.MatchString(sessionID) {
		return "", fmt.Errorf("%w: session ID %q", ports.ErrInvalidSummary, sessionID)
	}
	return strings.NewReplacer(
		"{{SESSION_ID}}", sessionID,
		"{{WHOLE}}", strconv.Itoa(ports.TranscriptHeadBytes+ports.TranscriptTailBytes),
		"{{HEAD}}", strconv.Itoa(ports.TranscriptHeadBytes),
		"{{TAIL}}", strconv.Itoa(ports.TranscriptTailBytes),
	).Replace(transcriptScriptTemplate), nil
}

func (Driver) ValidSummarySessionID(id string) bool {
	return validClaudeSessionID.MatchString(id)
}

// LogScript reads the session's transcript wherever Claude Code wrote it.
// The version the collection reported is the transcript file itself rather
// than a stream marker, so it is not needed to build the fixed script.
func (Driver) LogScript(sessionID string, _ ports.LogVersion) (string, error) {
	return buildTranscriptScript(sessionID)
}

func (Driver) Excerpt(out []byte, _ string) (string, bool, error) {
	data, err := ports.ParseTranscriptOutput(out)
	if err != nil {
		return "", false, err //nolint:wrapcheck // preserve transcript parse errors
	}
	excerpt, ok := buildExcerpt(data)
	return excerpt, ok, nil
}

func (Driver) SourceVersion() string { return "" }

// logLine is the part of a conversation log line that is read.
type logLine struct {
	Type    string `json:"type"`
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	IsSidechain bool `json:"isSidechain"`
}

// parseLogMessages reads the messages in chunk. dropFirst and dropLast skip
// a first or last line that a byte limit cut in the middle.
func parseLogMessages(chunk []byte, dropFirst, dropLast bool) []ports.ConversationMessage {
	// bytes.Split always returns at least one element, so there is always
	// a first and a last row to drop.
	rows := bytes.Split(chunk, []byte("\n"))
	if dropFirst {
		rows = rows[1:]
	}
	if dropLast {
		rows = rows[:len(rows)-1]
	}
	var messages []ports.ConversationMessage
	for _, row := range rows {
		var line logLine
		if json.Unmarshal(row, &line) != nil || line.IsSidechain {
			continue
		}
		if line.Type != ports.LogRoleUser && line.Type != ports.LogRoleAssistant {
			continue
		}
		if text := strings.TrimSpace(ports.MessageText(line.Message.Content)); text != "" {
			messages = append(messages, ports.ConversationMessage{Role: line.Type, Text: text})
		}
	}
	return messages
}

// buildExcerpt is what claude is given to summarize: the session's first
// instruction, which says what the task is, and its most recent messages,
// which say where it stands. ok is false when the log holds no message this
// reading understands.
func buildExcerpt(data ports.TranscriptData) (string, bool) {
	var early, recent []ports.ConversationMessage
	if data.Whole {
		early = parseLogMessages(data.Head, false, false)
		recent = early
	} else {
		early = parseLogMessages(data.Head, false, true)
		recent = parseLogMessages(data.Tail, true, false)
	}
	return ports.FormatExcerpt(data.Whole, early, recent)
}
