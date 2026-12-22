package hostlink

import (
	"context"
	"errors"
	"fmt"
	"time"

	"panemux/internal/host"
	"panemux/internal/hostexec"
)

// LaunchExecutorOptions configures the launch execution adapter. Execution
// is shared with observation and stays owned by the composition root.
type LaunchExecutorOptions struct {
	Execution   *hostexec.Pool
	HostTimeout time.Duration
}

// LaunchExecutor runs composed task launch scripts through the shared host
// execution pool. It owns the fixed `sh -s` invocation, the launch timeout,
// and the transport error shape; it never inspects or alters the script.
type LaunchExecutor struct {
	execution   *hostexec.Pool
	hostTimeout time.Duration
}

// NewLaunchExecutor returns the launch execution port's host adapter.
func NewLaunchExecutor(opts LaunchExecutorOptions) *LaunchExecutor {
	if opts.Execution == nil {
		panic("hostlink: no host execution pool")
	}
	if opts.HostTimeout <= 0 {
		opts.HostTimeout = defaultHostTimeout
	}
	return &LaunchExecutor{execution: opts.Execution, hostTimeout: opts.HostTimeout}
}

// RunLaunch runs script with `sh -s` on a host: locally through the pool's
// local runner, remotely over the host's connection with the script on
// standard input.
func (e *LaunchExecutor) RunLaunch(ctx context.Context, name, script string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, e.hostTimeout)
	defer cancel()
	out, err := e.execution.Run(ctx, host.Host(name), script)
	if err != nil {
		var runErr *hostexec.RunError
		if errors.As(err, &runErr) {
			if runErr.TimedOut {
				return nil, fmt.Errorf("task launch on %s did not finish within %s", name, e.hostTimeout)
			}
			return nil, fmt.Errorf("run task launch on %s: %w", name, err)
		}
		return nil, err //nolint:wrapcheck // preserve connection setup errors
	}
	return out, nil
}
