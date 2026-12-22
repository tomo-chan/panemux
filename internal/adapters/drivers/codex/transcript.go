package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"panemux/internal/ports"
)

const codexMessageType = "message"

// codexTranscriptScriptTemplate is the same byte framing and
// mtime/size/path ordering as the stopped-session collector, with Codex's
// rollout location and multi-key sort fixed in the script. The only value in
// it is a session ID that passed validUUID and is single-quoted.
const codexTranscriptScriptTemplate = `set -u
LC_ALL=C
export LC_ALL
sid='{{SESSION_ID}}'
if stat -c %Y / >/dev/null 2>&1; then
	mtime() { stat -c '%Y %s' "$1"; }
else
	mtime() { stat -f '%m %z' "$1"; }
fi
best=$(for p in "$HOME"/.codex/sessions/*/*/*/"rollout-"*-"$sid.jsonl"; do
	[ -f "$p" ] || continue
	t=$(mtime "$p" 2>/dev/null) && echo "$t $p"
done | sort -k1,1nr -k2,2nr -k3r | head -n 1)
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

// buildCodexTranscriptScript reads a standard Codex rollout. Only a UUID
// enters the fixed glob; neither log content nor a caller's path selects a
// command. Task collection and reader selection must agree.
func buildCodexTranscriptScript(sessionID string) (string, error) {
	if !validUUID.MatchString(sessionID) {
		return "", fmt.Errorf("%w: invalid codex session ID", ports.ErrInvalidSummary)
	}
	return strings.NewReplacer(
		"{{SESSION_ID}}", sessionID,
		"{{WHOLE}}", strconv.Itoa(ports.TranscriptHeadBytes+ports.TranscriptTailBytes),
		"{{HEAD}}", strconv.Itoa(ports.TranscriptHeadBytes),
		"{{TAIL}}", strconv.Itoa(ports.TranscriptTailBytes),
	).Replace(codexTranscriptScriptTemplate), nil
}

func buildCodexTranscriptScriptForLog(sessionID string, log ports.LogVersion) (string, error) {
	script, err := buildCodexTranscriptScript(sessionID)
	if err != nil {
		return "", err
	}
	if log.File == "" {
		return script, nil
	}
	id, ok := rolloutSessionID(log.File)
	if !ok || id != sessionID || log.ModTime < 0 || log.Size < 0 {
		return "", ports.ErrInvalidSummary
	}
	script = strings.Replace(script, `"rollout-"*-"$sid.jsonl"`, "'"+log.File+"'", 1)
	version := strconv.FormatInt(log.ModTime, 10) + " " + strconv.FormatInt(log.Size, 10)
	check := `[ "$(mtime "$best" 2>/dev/null)" = '` + version + `' ] || { echo '::panemux-transcript changed'; exit 0; }
`
	script = strings.Replace(script, `size=$(wc -c`, check+`size=$(wc -c`, 1)
	script = strings.Replace(script, "echo '::end'", check+"echo '::end'", 1)
	return script, nil
}

func parseCodexTranscriptOutput(out []byte, sessionID string) (ports.TranscriptData, error) {
	data, err := ports.ParseTranscriptOutput(out)
	if err != nil {
		return ports.TranscriptData{}, errors.New("codex conversation log could not be read")
	}
	first, _, _ := bytes.Cut(data.Head, []byte("\n"))
	var meta struct {
		Type    string `json:"type"`
		Payload struct {
			ID string `json:"id"`
		} `json:"payload"`
	}
	if json.Unmarshal(first, &meta) != nil || meta.Type != "session_meta" || meta.Payload.ID != sessionID {
		return ports.TranscriptData{}, errors.New("codex conversation log has an invalid session header")
	}
	return data, nil
}

// Codex rollouts are an unpublished format. Read only canonical response_item
// messages, never event_msg mirrors, reasoning, calls, results or attachments.
// A message ID deduplicates replayed response items; identical text from
// distinct messages (or messages without IDs) is legitimate conversation.
func buildCodexExcerpt(data ports.TranscriptData) (string, bool) {
	seen := map[string]bool{}
	early := parseCodexLogMessages(data.Head, false, !data.Whole, seen)
	recent := early
	if !data.Whole {
		recent = parseCodexLogMessages(data.Tail, true, false, seen)
	}
	return ports.FormatExcerpt(data.Whole, early, recent)
}

func parseCodexLogMessages(chunk []byte, dropFirst, dropLast bool, seen map[string]bool) []ports.ConversationMessage {
	rows := bytes.Split(chunk, []byte("\n"))
	if dropFirst {
		rows = rows[1:]
	}
	if dropLast {
		rows = rows[:len(rows)-1]
	}
	var messages []ports.ConversationMessage
	for _, row := range rows {
		var line struct {
			Type    string `json:"type"`
			Payload struct {
				Type    string               `json:"type"`
				ID      string               `json:"id"`
				Role    string               `json:"role"`
				Content []ports.ContentBlock `json:"content"`
			} `json:"payload"`
		}
		if json.Unmarshal(row, &line) != nil || line.Type != codexResponseItem || line.Payload.Type != codexMessageType {
			continue
		}
		p := line.Payload
		if p.Role != ports.LogRoleUser && p.Role != ports.LogRoleAssistant {
			continue
		}
		if p.ID != "" && seen[p.ID] {
			continue
		}
		var parts []string
		for _, block := range p.Content {
			if (p.Role == ports.LogRoleUser && block.Type == "input_text") ||
				(p.Role == ports.LogRoleAssistant && block.Type == "output_text") {

				text := strings.TrimSpace(block.Text)
				if p.Role == ports.LogRoleUser {
					text = codexConversationText(text)
				}
				if text != "" {
					parts = append(parts, text)
				}
			}
		}
		if len(parts) > 0 {
			messages = append(messages, ports.ConversationMessage{Role: p.Role, Text: strings.Join(parts, "\n")})
			if p.ID != "" {
				seen[p.ID] = true
			}
		}
	}
	return messages
}

// Codex injects global/project AGENTS and environment descriptions as user
// messages. They are context, not the conversation's first request. Strip only
// complete, leading wrappers; ordinary mentions/quotes remain conversation.
// This is separate from the summarizer's own inherited Codex configuration.
func codexConversationText(text string) string {
	if strings.HasPrefix(text, "# AGENTS.md instructions for ") {
		_, after, opened := strings.Cut(text, "<INSTRUCTIONS>")
		_, rest, closed := strings.Cut(after, "</INSTRUCTIONS>")
		if opened && closed {
			text = strings.TrimSpace(rest)
		}
	}
	if strings.HasPrefix(text, "<environment_context>") {
		if _, rest, ok := strings.Cut(text, "</environment_context>"); ok {
			text = strings.TrimSpace(rest)
		}
	}
	return text
}
