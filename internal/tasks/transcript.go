package tasks

import "panemux/internal/ports"

// The shared summary error, transcript byte budget and truncation helpers
// still used in the task core. They are panemux's cross-agent contract and
// live in internal/ports, where a driver can use them without importing the
// task core; these aliases keep the core's existing names.

// ErrInvalidSummary is a summary request refused before anything ran.
var ErrInvalidSummary = ports.ErrInvalidSummary

const (
	// transcriptHeadBytes and transcriptTailBytes are how much of a log the
	// host sends: its start, where the first instruction is, and its end.
	transcriptHeadBytes = ports.TranscriptHeadBytes
	transcriptTailBytes = ports.TranscriptTailBytes
	truncationMark      = ports.TruncationMark
)

// truncateUTF8 cuts s to at most limit bytes, on a character boundary, and
// marks the cut, which it adds past the limit.
func truncateUTF8(s string, limit int) string {
	return ports.TruncateUTF8(s, limit)
}
