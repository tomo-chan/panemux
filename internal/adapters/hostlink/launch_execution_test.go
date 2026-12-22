package hostlink

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/hostexec"
	"panemux/internal/session"
)

type launchTestConn struct {
	run func(context.Context, string, io.Reader) ([]byte, error)
}

func (c *launchTestConn) Run(ctx context.Context, cmd string, stdin io.Reader) ([]byte, error) {
	return c.run(ctx, cmd, stdin)
}
func (c *launchTestConn) InspectGitContext(context.Context, string) (session.GitContext, error) {
	return session.GitContext{}, nil
}
func (c *launchTestConn) Ping(context.Context) error { return nil }
func (c *launchTestConn) Close() error               { return nil }

type launchError struct{ error }

func (e launchError) ExitStatus() int { return 1 }

func TestLaunchExecutorRunsTheScriptLikeATaskLaunch(t *testing.T) {
	var gotScript, gotCommand string
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"dev"} },
		Dial: func(string) (hostexec.Conn, error) {
			return &launchTestConn{run: func(_ context.Context, cmd string, stdin io.Reader) ([]byte, error) {
				gotCommand = cmd
				data, err := io.ReadAll(stdin)
				require.NoError(t, err)
				gotScript = string(data)
				return []byte("answer\n"), nil
			}}, nil
		},
		RunLocal: func(_ context.Context, script string) ([]byte, error) {
			gotScript = script
			return []byte("answer\n"), nil
		},
	})
	defer pool.Close()
	executor := NewLaunchExecutor(LaunchExecutorOptions{Execution: pool, HostTimeout: time.Second})

	for _, host := range []string{"", "dev"} {
		t.Run("host "+host, func(t *testing.T) {
			gotScript, gotCommand = "", ""
			out, err := executor.RunLaunch(context.Background(), host, "script\n")
			require.NoError(t, err)
			assert.Equal(t, []byte("answer\n"), out)
			assert.Equal(t, "script\n", gotScript)
			if host != "" {
				assert.Equal(t, "sh -s", gotCommand)
			}
		})
	}
}

func TestLaunchExecutorErrorShape(t *testing.T) {
	tests := []struct {
		name string
		run  func(context.Context, string, io.Reader) ([]byte, error)
		want string
	}{
		{name: "host command failure", run: func(context.Context, string, io.Reader) ([]byte, error) {
			return nil, launchError{errors.New("exit status 1")}
		}, want: "run task launch on dev: exit status 1"},
		{name: "timeout", run: func(ctx context.Context, _ string, _ io.Reader) ([]byte, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}, want: "task launch on dev did not finish within 20ms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pool := hostexec.New(hostexec.Options{
				Hosts: func() []string { return []string{"dev"} },
				Dial: func(string) (hostexec.Conn, error) {
					return &launchTestConn{run: tt.run}, nil
				},
			})
			defer pool.Close()
			executor := NewLaunchExecutor(LaunchExecutorOptions{Execution: pool, HostTimeout: 20 * time.Millisecond})

			_, err := executor.RunLaunch(context.Background(), "dev", "script")

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestLaunchExecutorPreservesConnectionSetupErrors(t *testing.T) {
	pool := hostexec.New(hostexec.Options{Hosts: func() []string { return []string{"dev"} }})
	defer pool.Close()
	executor := NewLaunchExecutor(LaunchExecutorOptions{Execution: pool})

	_, err := executor.RunLaunch(context.Background(), "missing", "script")

	assert.ErrorIs(t, err, hostexec.ErrUnknownHost)
}

func TestNewLaunchExecutorRequiresAnExecutionPool(t *testing.T) {
	assert.PanicsWithValue(t, "hostlink: no host execution pool", func() {
		NewLaunchExecutor(LaunchExecutorOptions{})
	})
}
