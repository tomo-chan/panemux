package tasks

import "panemux/internal/ports"

// The shared summary error used in the task core lives in internal/ports,
// where a driver can use it without importing the task core; this alias keeps
// the core's existing name.

// ErrInvalidSummary is a summary request refused before anything ran.
var ErrInvalidSummary = ports.ErrInvalidSummary
