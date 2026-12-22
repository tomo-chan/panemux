package app

import "panemux/internal/ports"

// The shared summary error used by the application lives in internal/ports,
// where a driver can use it without importing the application; this alias keeps
// the application's existing name.

// ErrInvalidSummary is a summary request refused before anything ran.
var ErrInvalidSummary = ports.ErrInvalidSummary
