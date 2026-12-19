package tasks

import (
	"encoding/json"

	"panemux/internal/ports"
)

// The byte framing, conversation-message shape and excerpt budgets used when
// a task's log is read for its summary. They are panemux's cross-agent
// contract and live in internal/ports; these aliases keep the core's existing
// names while codex, devin and the fixture agent move in later stage-4
// changes. Each agent's own reader selects which records are messages.

// ErrInvalidSummary is a summary request refused before anything ran.
var ErrInvalidSummary = ports.ErrInvalidSummary

// ErrNoTranscript is a log the host no longer has.
var ErrNoTranscript = ports.ErrNoTranscript

const (
	// transcriptHeadBytes and transcriptTailBytes are how much of a log the
	// host sends: its start, where the first instruction is, and its end.
	transcriptHeadBytes = ports.TranscriptHeadBytes
	transcriptTailBytes = ports.TranscriptTailBytes
	// excerptFirstBytes bounds the first instruction in the excerpt,
	// excerptMessageBytes each recent message, and excerptRecentBytes all
	// recent messages together.
	excerptFirstBytes   = ports.ExcerptFirstBytes
	excerptMessageBytes = ports.ExcerptMessageBytes
	excerptRecentBytes  = ports.ExcerptRecentBytes

	excerptFirstHeading  = ports.ExcerptFirstHeading
	excerptRecentHeading = ports.ExcerptRecentHeading
	logRoleUser          = ports.LogRoleUser
	logRoleAssistant     = ports.LogRoleAssistant
	truncationMark       = ports.TruncationMark
)

// transcriptData is what the host sent of one log. Whole means Head is the
// entire log; otherwise Head and Tail are its two ends, each cut mid-line.
type transcriptData = ports.TranscriptData

// logMessage is one message of the conversation: who said it and its text.
type logMessage = ports.ConversationMessage

type contentBlock = ports.ContentBlock

// parseTranscriptOutput reads the fetch script's output. The body is read by
// the length the header announces, never by looking for a marker, since the
// log itself can hold any text.
func parseTranscriptOutput(out []byte) (transcriptData, error) {
	return ports.ParseTranscriptOutput(out) //nolint:wrapcheck // preserve transcript parse errors
}

// formatExcerpt applies the shared text budgets after an agent-specific reader
// has selected conversation messages.
func formatExcerpt(whole bool, early, recent []logMessage) (string, bool) {
	return ports.FormatExcerpt(whole, early, recent)
}

// messageText is a message's content when it is a string, or its "text"
// blocks joined when it is a list of blocks. Any other block — tool use,
// tool result, thinking, an image — is left out.
func messageText(content json.RawMessage) string {
	return ports.MessageText(content)
}

// truncateUTF8 cuts s to at most limit bytes, on a character boundary, and
// marks the cut, which it adds past the limit.
func truncateUTF8(s string, limit int) string {
	return ports.TruncateUTF8(s, limit)
}
