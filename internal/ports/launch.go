package ports

import "io"

// LaunchDriver is an agent's part of starting a new session: what the
// session is known by, and the fixed shell command that starts the agent.
// The application composes and runs the command; the driver owns only the
// agent-specific fragment and identity rule.
type LaunchDriver interface {
	// NewSession names a new session: the session ID the agent is started
	// with — "" when the agent picks its own once it runs — and the tmux
	// session it runs in.
	NewSession(r io.Reader) (sessionID, tmuxSession string, err error)
	// ValidNewSessionID reports whether id is one NewSession could have
	// returned.
	ValidNewSessionID(id string) bool
	// NewCommand is a fixed shell fragment, run once the agent's binary is
	// found, that sets run: the `sh -c` script that starts the agent with
	// the prompt, the binary, the session ID and the working directory as
	// $1–$4.
	NewCommand() string
	// LaunchNote is a fixed text on what to know before starting a new
	// session, "" when there is nothing to say.
	LaunchNote() string
	// LaunchRefusals are the refusal codes the driver's fragment prints,
	// beyond the launch script's own, each with its fixed message.
	LaunchRefusals() map[string]string
}

// ResumeDriver is an agent's part of reopening one of its sessions.
type ResumeDriver interface {
	// ValidResumeSessionID reports whether id may be passed to the agent's
	// resume. It is checked again on the listed task's ID.
	ValidResumeSessionID(id string) bool
	// TmuxSessionFor names the tmux session a resume of id runs in.
	TmuxSessionFor(id string) string
	// ResumeCommand is a fixed shell fragment that sets resume: the
	// `sh -c` script that starts the agent with the working directory, the
	// binary and the session ID as $1–$3.
	ResumeCommand() string
	// ResumeRefusals are the refusal codes the driver's fragment prints,
	// beyond the launch script's own, each with its fixed message.
	ResumeRefusals() map[string]string
}
