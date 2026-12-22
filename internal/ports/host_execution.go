package ports

import (
	"context"
	"errors"
)

// HostExecution is the shared host execution port. Scripts are fixed trusted
// application text; values travel as positional arguments. The host name is
// an ssh_connections key, or "" for the panemux host.
type HostExecution interface {
	Run(context.Context, string, string, ...string) ([]byte, error)
	ValidateHost(string) error
	Reconnect(string) error
	Forget(string)
	Retain([]string)
	Close()
}

var (
	// ErrConnecting reports that a host connection is still being established.
	ErrConnecting = errors.New("connecting")
	// ErrUnknownHost reports a host outside the panemux host and the configured
	// ssh_connections keys.
	ErrUnknownHost = errors.New("unknown host")
)

// HostRunError distinguishes an exec failure on a healthy connection from
// connection setup errors. TimedOut marks a context deadline rather than a
// broken connection.
type HostRunError struct {
	Err      error
	TimedOut bool
}

func (e *HostRunError) Error() string { return e.Err.Error() }
func (e *HostRunError) Unwrap() error { return e.Err }
