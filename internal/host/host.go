// Package host defines host identity without owning any I/O.
package host

import (
	"context"
	"io"
)

// Host is an ssh_connections key, or the empty name for the panemux host.
type Host string

const Local Host = ""

// HostID is the relay protocol identity: local for the panemux host, ssh:<key> otherwise.
func (h Host) HostID() string {
	if h == Local {
		return "local"
	}
	return "ssh:" + string(h)
}

// Runner executes fixed script text with data in positional arguments on one host.
type Runner interface {
	Run(context.Context, string, ...string) ([]byte, error)
}

// Executor is the shared host execution port. Scripts are supplied by trusted application code.
type Executor interface {
	Run(context.Context, Host, string, ...string) ([]byte, error)
}

// InputExecutor runs trusted fixed script text with a separate, arbitrary stdin
// stream (for example an archive). Arguments remain data. Output includes stderr
// so an installer failure can be explained without losing its exit error.
type InputExecutor interface {
	RunInput(context.Context, Host, string, io.Reader, ...string) ([]byte, error)
}

// Bind selects a host without allocating or owning a connection.
func Bind(e Executor, h Host) Runner { return bound{e, h} }

type bound struct {
	executor Executor
	host     Host
}

func (b bound) Run(ctx context.Context, script string, args ...string) ([]byte, error) {
	return b.executor.Run(ctx, b.host, script, args...) //nolint:wrapcheck // preserve execution errors
}
