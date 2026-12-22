package app

import "panemux/internal/ports"

// The shared summary shape and schema every agent's summary runner honors
// (issue #258) live in internal/ports so a driver can implement its runner
// without importing the application; these aliases keep the application's existing names.

// Summary is what the summarizing agent made of a conversation: what the task
// is and where it stands, and the work left, most immediate first.
type Summary = ports.Summary

// SummarizeFunc turns a conversation excerpt into a Summary.
type SummarizeFunc = ports.SummarizeFunc

// summarySchema is the structured answer the runners are asked for.
const summarySchema = ports.SummarySchema
