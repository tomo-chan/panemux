package hostagent

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/host"
	"panemux/internal/hosttools"
)

type inputFunc func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error)

func (f inputFunc) RunInput(
	ctx context.Context, h host.Host, script string, input io.Reader, args ...string,
) ([]byte, error) {
	return f(ctx, h, script, input, args...)
}

func (f inputFunc) RunInputEndpoint(
	ctx context.Context, h host.Host, _, script string, input io.Reader, args ...string,
) ([]byte, error) {
	return f(ctx, h, script, input, args...)
}

type endpointAwareInput struct {
	inputFunc
	endpointInput func(context.Context, host.Host, string, string, io.Reader, ...string) ([]byte, error)
}

func (e endpointAwareInput) RunInputEndpoint(
	ctx context.Context, h host.Host, endpoint, script string, input io.Reader, args ...string,
) ([]byte, error) {
	return e.endpointInput(ctx, h, endpoint, script, input, args...)
}

type unscopedInputFunc func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error)

func (f unscopedInputFunc) RunInput(
	ctx context.Context, h host.Host, script string, input io.Reader, args ...string,
) ([]byte, error) {
	return f(ctx, h, script, input, args...)
}

func TestToolStartEndpointUsesEndpointScopedInput(t *testing.T) {
	var gotEndpoint string
	input := endpointAwareInput{
		inputFunc: inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
			return nil, errors.New("unscoped input must not start an endpoint-bound write")
		}),
		endpointInput: func(_ context.Context, _ host.Host, endpoint, _ string, _ io.Reader,
			_ ...string) ([]byte, error) {
			gotEndpoint = endpoint
			return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
		},
	}
	tool := NewTool(input, Source{})

	path, err := tool.startEndpoint(context.Background(), "remote", "endpoint-a")

	require.NoError(t, err)
	require.Equal(t, "/runtime/demo/agent.sock", path)
	require.Equal(t, "endpoint-a", gotEndpoint)
}

func TestToolStartEndpointFailsClosedWithoutScopedInput(t *testing.T) {
	tool := NewTool(unscopedInputFunc(func(context.Context, host.Host, string, io.Reader,
		...string) ([]byte, error) {
		return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
	}), Source{})

	_, err := tool.startEndpoint(context.Background(), "remote", "endpoint-a")

	require.ErrorContains(t, err, "endpoint-scoped host input")
}

func TestToolStartEndpointRequiresAConfirmedEndpointForARemoteHost(t *testing.T) {
	started := false
	tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		started = true
		return nil, errors.New("agent startup must not run")
	}), Source{})

	_, err := tool.startEndpoint(context.Background(), "remote", "")
	require.ErrorContains(t, err, "confirmed endpoint is required for an endpoint-bound agent write")
	require.False(t, started, "an unbound remote startup must be rejected before host input execution")
}

func TestToolPreservesExitErrorAndDiagnostics(t *testing.T) {
	exit := errors.New("exit status 23")
	tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		return []byte("installer diagnostic"), exit
	}), Source{})
	_, err := tool.Install(context.Background(), "build")
	require.ErrorIs(t, err, exit)
	require.ErrorContains(t, err, "installer diagnostic")
	require.ErrorIs(t, tool.Stop(context.Background(), "build"), exit)
}

func TestToolVersionAndFallback(t *testing.T) {
	tool := NewTool(inputFunc(func(
		_ context.Context, _ host.Host, script string, _ io.Reader, _ ...string,
	) ([]byte, error) {
		require.True(t, strings.Contains(script, "$HOME"))
		return []byte("::panemux-agent\n{\"version\":\"1.2.3\",\"protocol\":3}\n"), nil
	}), Source{Version: "1.2.3"})
	require.Equal(t, hosttools.Installed, tool.Check(context.Background(), "build").Status)
	tool.Fallback("build", ErrProtocol)
	state := tool.Check(context.Background(), "build")
	require.Equal(t, hosttools.Outdated, state.Status)
	require.Contains(t, state.Error, "protocol")
}
