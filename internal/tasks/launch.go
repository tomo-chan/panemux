package tasks

import "panemux/internal/app"

// Launching and resuming tasks (issues #257 and #264) is owned by
// internal/app. These aliases keep the API compatibility names.

var ErrInvalidLaunch = app.ErrInvalidLaunch
var ErrNoStoppedTask = app.ErrNoStoppedTask

type LaunchError = app.LaunchError
type LaunchRequest = app.LaunchRequest
type Launched = app.Launched

const (
	RefusedNoTmux          = app.RefusedNoTmux
	RefusedNoCWD           = app.RefusedNoCWD
	RefusedNoClaude        = "no-claude"
	RefusedNoCodex         = "no-codex"
	RefusedNoDevin         = "no-devin"
	RefusedTmuxExists      = app.RefusedTmuxExists
	RefusedTmuxFailed      = app.RefusedTmuxFailed
	RefusedPromptFile      = app.RefusedPromptFile
	RefusedShellNoHandover = app.RefusedShellNoHandover
	RefusedUnsupported     = app.RefusedUnsupported
)
