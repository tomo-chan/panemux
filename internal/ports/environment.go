package ports

// PaneEnvironment is the inversion point through which an adjacent component
// customizes terminal startup without the terminal layer importing it. The
// terminal sessions decide when pane environments and remote commands are
// built; the implementation supplies only opaque environment entries and
// fixed shell fragments.
type PaneEnvironment interface {
	// LocalEnvironment returns extra entries for a local pane. Entries are
	// used even when err is non-nil, so an implementation can degrade while
	// still clearing inherited unsafe markers.
	LocalEnvironment() ([]string, error)
	// SSHSetup is a fixed one-line shell fragment prepended to an SSH pane's
	// setup. Empty means no customization.
	SSHSetup() string
	// TmuxEnvironment describes the customization of a newly created remote
	// tmux session. A zero value leaves the tmux command unchanged.
	TmuxEnvironment() TmuxEnvironment
}

// TmuxEnvironment carries opaque shell fragments for a remote tmux session.
// The values must be fixed implementation-owned literals: the terminal layer
// quotes the outer command but deliberately does not reinterpret these
// fragments.
type TmuxEnvironment struct {
	// Install prepares any host-local files the customization needs.
	Install string
	// Executable is the shell word whose executability decides whether the
	// customization is active.
	Executable string
	// ShellSetup runs inside the newly created pane before its default
	// command or shell is exec'd.
	ShellSetup string
	// Variables are complete shell words appended as tmux new-session -e
	// operands, in order.
	Variables []string
}
