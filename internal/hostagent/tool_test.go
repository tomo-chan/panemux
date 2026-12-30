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

func (inputFunc) EndpointIdentity(string) (string, bool) { return "test-endpoint", true }

type endpointProbeInput struct {
	endpoint        string
	confirmEndpoint string
	probeErr        error
	unscopedScripts []string
}

func (e *endpointProbeInput) RunInput(
	_ context.Context, _ host.Host, script string, _ io.Reader, _ ...string,
) ([]byte, error) {
	e.unscopedScripts = append(e.unscopedScripts, script)
	if script != ":" {
		return nil, errors.New("only the fixed endpoint confirmation probe may run unscoped")
	}
	if e.probeErr != nil {
		return nil, e.probeErr
	}
	if e.confirmEndpoint != "" {
		e.endpoint = e.confirmEndpoint
	}
	return nil, nil
}

func (e *endpointProbeInput) EndpointIdentity(string) (string, bool) {
	return e.endpoint, e.endpoint != ""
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
	tool.setFallback("build", "test-endpoint", ErrProtocol)
	state := tool.Check(context.Background(), "build")
	require.Equal(t, hosttools.Outdated, state.Status)
	require.Contains(t, state.Error, "protocol")
}

type endpointSwitchingInput struct {
	run           func(endpoint, script string) ([]byte, error)
	endpoint      string
	endpointCalls []string
	unscopedCalls int
}

func (e *endpointSwitchingInput) RunInput(
	_ context.Context, _ host.Host, script string, _ io.Reader, _ ...string,
) ([]byte, error) {
	e.unscopedCalls++
	return e.run(e.endpoint, script)
}

func (e *endpointSwitchingInput) RunInputEndpoint(
	_ context.Context, _ host.Host, endpoint, script string, _ io.Reader, _ ...string,
) ([]byte, error) {
	e.endpointCalls = append(e.endpointCalls, endpoint)
	if endpoint != e.endpoint {
		return nil, errors.New("endpoint mismatch")
	}
	return e.run(endpoint, script)
}

func (e *endpointSwitchingInput) EndpointIdentity(string) (string, bool) {
	return e.endpoint, e.endpoint != ""
}

func TestToolConfirmedEndpointProbeOutcomes(t *testing.T) {
	t.Run("probe completes connection identity", func(t *testing.T) {
		input := &endpointProbeInput{confirmEndpoint: "endpoint-a"}
		tool := NewTool(input, Source{})

		endpoint, err := tool.confirmedEndpoint(context.Background(), "remote")

		require.NoError(t, err)
		require.Equal(t, "endpoint-a", endpoint)
		require.Equal(t, []string{":"}, input.unscopedScripts)
	})

	t.Run("probe failure fails closed", func(t *testing.T) {
		probeErr := errors.New("ssh dial failed")
		input := &endpointProbeInput{probeErr: probeErr}
		tool := NewTool(input, Source{})

		_, err := tool.confirmedEndpoint(context.Background(), "remote")

		require.ErrorIs(t, err, probeErr)
		require.ErrorContains(t, err, "confirm host endpoint")
	})

	t.Run("connection without identity fails closed", func(t *testing.T) {
		input := &endpointProbeInput{}
		tool := NewTool(input, Source{})

		_, err := tool.confirmedEndpoint(context.Background(), "remote")

		require.ErrorContains(t, err, "confirmed endpoint unavailable after remote host connection")
		require.Equal(t, []string{":"}, input.unscopedScripts)
	})
}

func TestToolLifecycleFailsClosedWithoutAConfirmedEndpoint(t *testing.T) {
	newTool := func() *Tool {
		return NewTool(unscopedInputFunc(func(context.Context, host.Host, string, io.Reader,
			...string) ([]byte, error) {
			return nil, errors.New("host input must not run without a confirmed endpoint")
		}), Source{})
	}

	state := newTool().Check(context.Background(), "remote")
	require.Equal(t, hosttools.Unknown, state.Status)
	require.Contains(t, state.Error, "confirmed endpoint unavailable")

	_, err := newTool().Install(context.Background(), "remote")
	require.ErrorContains(t, err, "confirmed endpoint unavailable")

	require.ErrorContains(t, newTool().Stop(context.Background(), "remote"), "confirmed endpoint unavailable")

	_, err = newTool().start(context.Background(), "remote")
	require.ErrorContains(t, err, "confirmed endpoint unavailable")
}

func TestToolRunForEndpointRequiresAConfirmedEndpoint(t *testing.T) {
	tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		t.Fatal("an endpointless remote probe must not execute host input")
		return nil, nil
	}), Source{})

	_, err := tool.runForEndpoint(context.Background(), "remote", "", checkScript, nil)
	require.ErrorContains(t, err, "confirmed endpoint is required for remote host input")
}

func TestToolEnableFailsClosedWithoutAConfirmedEndpoint(t *testing.T) {
	tool := NewTool(unscopedInputFunc(func(context.Context, host.Host, string, io.Reader,
		...string) ([]byte, error) {
		return []byte("::panemux-agent\n{\"version\":\"1.2.3\",\"protocol\":3}\n"), nil
	}), Source{})

	_, err := tool.Enable(context.Background(), "remote")
	require.ErrorContains(t, err, "confirmed endpoint unavailable")
}

func TestToolMissingStateDoesNotCrossEndpointReplacement(t *testing.T) {
	var probes []string
	input := endpointAwareInput{
		inputFunc: inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
			return nil, errors.New("unscoped input must not start an endpoint-bound write")
		}),
		endpointInput: func(_ context.Context, _ host.Host, endpoint, _ string, _ io.Reader,
			_ ...string) ([]byte, error) {
			probes = append(probes, endpoint)
			if endpoint == "endpoint-a" {
				return []byte("::panemux-agent\n{\"missing\":true}"), nil
			}
			return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
		},
	}
	tool := NewTool(input, Source{})

	_, err := tool.startEndpoint(context.Background(), "remote", "endpoint-a")
	require.ErrorIs(t, err, ErrMissing)
	path, err := tool.startEndpoint(context.Background(), "remote", "endpoint-b")

	require.NoError(t, err)
	require.Equal(t, "/runtime/demo/agent.sock", path)
	require.Equal(t, []string{"endpoint-a", "endpoint-b"}, probes)
}

func TestToolStoppedAndFallbackStateDoNotCrossEndpointReplacement(t *testing.T) {
	input := &endpointSwitchingInput{endpoint: "endpoint-a", run: func(_, script string) ([]byte, error) {
		switch script {
		case stopScript:
			return nil, nil
		case checkScript:
			return []byte("::panemux-agent\n{\"version\":\"dev\",\"protocol\":3}"), nil
		default:
			return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
		}
	}}
	tool := NewTool(input, Source{})

	require.NoError(t, tool.Stop(context.Background(), "remote"))
	input.endpoint = "endpoint-b"
	path, err := tool.start(context.Background(), "remote")

	require.NoError(t, err)
	require.Equal(t, "/runtime/demo/agent.sock", path)
	state := tool.Check(context.Background(), "remote")
	require.Empty(t, state.Error, "endpoint A's stopped fallback must not annotate endpoint B")
	require.Contains(t, input.endpointCalls, "endpoint-b")
}
