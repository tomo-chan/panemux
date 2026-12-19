package ports

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Reading a task's conversation log for its summary. The byte framing and
// excerpt budgets are panemux's contract across agents; each driver owns
// where its agent writes and which records are conversation messages.

// ErrInvalidSummary is a summary request refused before anything ran.
var ErrInvalidSummary = errors.New("invalid task summary request")

// ErrNoTranscript is a log the host no longer has.
var ErrNoTranscript = errors.New("the conversation log was not found on the host")

const (
	// TranscriptHeadBytes and TranscriptTailBytes are how much of a log the
	// host sends: its start, where the first instruction is, and its end.
	// Tool results make up most of a log's bytes, so the text of the
	// excerpt below is found in far more of it than the excerpt keeps.
	TranscriptHeadBytes = 256 << 10
	TranscriptTailBytes = 2 << 20
	// ExcerptFirstBytes bounds the first instruction in the excerpt,
	// ExcerptMessageBytes each recent message, and ExcerptRecentBytes all
	// recent messages together.
	ExcerptFirstBytes   = 4 << 10
	ExcerptMessageBytes = 2 << 10
	ExcerptRecentBytes  = 24 << 10

	// The two headings of an excerpt.
	ExcerptFirstHeading  = "The session's first instruction:"
	ExcerptRecentHeading = "The session's most recent messages, oldest first:"

	// The conversation roles an excerpt keeps.
	LogRoleUser      = "user"
	LogRoleAssistant = "assistant"

	transcriptHeader  = "::panemux-transcript "
	transcriptVersion = "v1 "
	transcriptNone    = "none"
	transcriptEnd     = "\n::end"

	contentBlockTypeText = "text"
)

// TranscriptData is what the host sent of one log. Whole means Head is the
// entire log; otherwise Head and Tail are its two ends, each cut mid-line.
type TranscriptData struct {
	Head  []byte
	Tail  []byte
	Whole bool
}

// ParseTranscriptOutput reads the fetch script's output. The body is read by
// the length the header announces, never by looking for a marker, since the
// log itself can hold any text.
func ParseTranscriptOutput(out []byte) (TranscriptData, error) {
	// The header starts a line; a login shell may print text before it.
	start := -1
	if bytes.HasPrefix(out, []byte(transcriptHeader)) {
		start = len(transcriptHeader)
	} else if i := bytes.Index(out, []byte("\n"+transcriptHeader)); i >= 0 {
		start = i + 1 + len(transcriptHeader)
	}
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — start is -1 or at least len(transcriptHeader), never 0
	if start < 0 {
		return TranscriptData{}, errors.New("conversation log output has no header")
	}
	lineEnd := bytes.IndexByte(out[start:], '\n')
	if lineEnd < 0 {
		return TranscriptData{}, errors.New("conversation log output ended in its header")
	}
	header := string(out[start : start+lineEnd])
	if header == transcriptNone {
		return TranscriptData{}, ErrNoTranscript
	}
	sizeText, ok := strings.CutPrefix(header, transcriptVersion)
	size, err := strconv.Atoi(sizeText)
	if !ok || err != nil || size < 0 {
		return TranscriptData{}, fmt.Errorf("conversation log output has an unknown header %q", header)
	}

	body := out[start+lineEnd+1:]
	data := TranscriptData{Whole: size <= TranscriptHeadBytes+TranscriptTailBytes}
	length := size
	if !data.Whole {
		length = TranscriptHeadBytes + TranscriptTailBytes
	}
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — a body of exactly length bytes fails the end check too
	if len(body) < length || !bytes.HasPrefix(body[length:], []byte(transcriptEnd)) {
		return TranscriptData{}, errors.New("conversation log output is incomplete")
	}
	if data.Whole {
		data.Head = body[:length]
	} else {
		data.Head = body[:TranscriptHeadBytes]
		data.Tail = body[TranscriptHeadBytes:length]
	}
	return data, nil
}

// ConversationMessage is one message of a conversation: who said it and its
// text.
type ConversationMessage struct {
	Role string
	Text string
}

// ContentBlock is one block of message content in the JSON shape several
// agents use.
type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// MessageText is a message's content when it is a string, or its "text"
// blocks joined when it is a list of blocks. Any other block — tool use,
// tool result, thinking, an image — is left out.
func MessageText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var blocks []ContentBlock
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, block := range blocks {
		if block.Type == contentBlockTypeText && strings.TrimSpace(block.Text) != "" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// FormatExcerpt applies the shared text budgets after an agent-specific reader
// has selected conversation messages.
func FormatExcerpt(whole bool, early, recent []ConversationMessage) (string, bool) {
	firstIndex := -1
	for i, message := range early {
		if message.Role == LogRoleUser {
			firstIndex = i
			break
		}
	}

	keptFrom := len(recent)
	used := 0
	for keptFrom > 0 {
		text := formatMessage(recent[keptFrom-1], ExcerptMessageBytes)
		if used+len(text) > ExcerptRecentBytes {
			break
		}
		used += len(text)
		keptFrom--
	}
	if firstIndex < 0 && keptFrom == len(recent) {
		return "", false
	}

	var b strings.Builder
	// In a whole log the first instruction is also a recent message when it
	// falls inside the kept range; it is not repeated then.
	if firstIndex >= 0 && (!whole || firstIndex < keptFrom) {
		b.WriteString(ExcerptFirstHeading + "\n")
		b.WriteString(formatMessage(early[firstIndex], ExcerptFirstBytes))
		b.WriteString("\n")
	}
	if keptFrom < len(recent) {
		b.WriteString(ExcerptRecentHeading + "\n")
		for _, message := range recent[keptFrom:] {
			b.WriteString(formatMessage(message, ExcerptMessageBytes))
		}
	}
	return b.String(), true
}

func formatMessage(message ConversationMessage, limit int) string {
	return "[" + message.Role + "] " + TruncateUTF8(message.Text, limit) + "\n\n"
}

// truncationMark marks where TruncateUTF8 cut a string.
const truncationMark = "…"

// TruncateUTF8 cuts s to at most limit bytes, on a character boundary, and
// marks the cut with truncationMark, which it adds past the limit.
func TruncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + truncationMark
}
