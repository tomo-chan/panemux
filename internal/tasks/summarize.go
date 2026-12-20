package tasks

import (
	"time"

	"panemux/internal/ports"
)

// The shared summary shape and the bounds every agent's summary runner
// honors (issue #258). The values live in internal/ports so a driver can
// implement its runner without importing the task core; these aliases keep
// the core's existing names while codex, devin and the fixture agent move
// in later stage-4 changes.

// Summary is what the summarizing agent made of a conversation: what the task
// is and where it stands, and the work left, most immediate first.
type Summary = ports.Summary

// SummarizeFunc turns a conversation excerpt into a Summary.
type SummarizeFunc = ports.SummarizeFunc

const (
	// summaryWaitDelay bounds the wait for a runner's output to close after
	// its process group was killed.
	summaryWaitDelay = time.Second

	// maxSummaryTextBytes, maxSummaryRemaining and maxSummaryItemBytes bound
	// what a summary may put on a card, whatever the runner answered.
	maxSummaryTextBytes = ports.MaxSummaryTextBytes
	maxSummaryRemaining = ports.MaxSummaryRemaining
	maxSummaryItemBytes = ports.MaxSummaryItemBytes

	// summaryInstructionDetails is the part of the prompt independent of how
	// the excerpt reaches the agent.
	summaryInstructionDetails = ports.SummaryInstructionDetails
	// summaryInstruction is the prompt when the excerpt arrives on stdin: a
	// compile-time literal.
	summaryInstruction = ports.SummaryInstruction
	// summarySchema is the structured answer the runners are asked for.
	summarySchema = ports.SummarySchema
)

// validModelIDString reports whether s can be stored, shown and logged as a
// model ID.
func validModelIDString(s string) bool {
	return ports.ValidModelIDString(s)
}
