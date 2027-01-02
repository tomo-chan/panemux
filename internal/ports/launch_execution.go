package ports

import "context"

// RemotePathValidator refuses a working-directory value that cannot safely
// cross panemux's remote shell boundary. kind names the value in the error.
// The application core owns when validation happens; the adapter owns the
// path syntax and shell-quoting rules.
type RemotePathValidator func(kind, path string) error

// HostCatalog validates host membership without exposing how hosts are
// configured or connected. The empty host is the panemux host and is valid.
type HostCatalog interface {
	ValidateHost(host string) error
}

// LaunchExecutor runs one already-composed, fixed task launch script on a
// host. The implementation owns the execution timeout, the literal shell
// invocation, connection failure handling, and the launch error text. Script
// text is trusted application output; request values reach it only through
// the validated heredocs and allowlisted fields the application composes.
type LaunchExecutor interface {
	RunLaunch(ctx context.Context, host, script string) ([]byte, error)
}

// ResumeTarget is the part of a stopped task's collected state its resume
// needs. TmuxSessionOccupied reports whether any collected task already uses
// the tmux session the resume would create.
type ResumeTarget struct {
	CWD                 string
	TmuxSessionOccupied bool
}

// TaskResumeLookup finds the stopped task a resume names in a fresh host
// collection. It is the launch use case's narrow read of the task-board
// application's current derivation.
type TaskResumeLookup interface {
	FindResumeTarget(ctx context.Context, host, agent, sessionID, tmuxSession string) (ResumeTarget, bool, error)
}

// ObservationInvalidator marks a host's previously published observation as
// stale. A successful launch changes what the host runs before the next
// collection can observe it.
type ObservationInvalidator interface {
	InvalidateObservation(host string)
}

// ProbeResetter clears a host's probe answer through the application service,
// so consumers of the service's availability are told about the reset.
type ProbeResetter interface {
	ResetProbe(host string)
}
