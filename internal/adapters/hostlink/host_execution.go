package hostlink

import (
	"context"

	"panemux/internal/host"
	"panemux/internal/ports"
)

type hostExecutionBackend interface {
	host.Executor
	ValidateHost(string) error
	Reconnect(string) error
	Forget(string)
	Retain([]string)
	Close()
}

type hostExecution struct {
	backend hostExecutionBackend
}

// NewHostExecution adapts the shared host execution pool to the application
// port's vendor-neutral host-name representation.
func NewHostExecution(backend hostExecutionBackend) ports.HostExecution {
	return hostExecution{backend: backend}
}

func (e hostExecution) Run(ctx context.Context, name, script string, args ...string) ([]byte, error) {
	return e.backend.Run(ctx, host.Host(name), script, args...) //nolint:wrapcheck // preserve execution errors
}

func (e hostExecution) ValidateHost(name string) error {
	return e.backend.ValidateHost(name) //nolint:wrapcheck // preserve pool errors
}

func (e hostExecution) Reconnect(name string) error {
	return e.backend.Reconnect(name) //nolint:wrapcheck // preserve pool errors
}

func (e hostExecution) Forget(name string) { e.backend.Forget(name) }

func (e hostExecution) Retain(names []string) { e.backend.Retain(names) }

func (e hostExecution) Close() { e.backend.Close() }
