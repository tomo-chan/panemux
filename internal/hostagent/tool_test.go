package hostagent

import (
	"context"
	"errors"
	"fmt"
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
		return fmt.Appendf(nil, "::panemux-agent\n{\"version\":\"1.2.3\",\"protocol\":%d}\n", Protocol), nil
	}), Source{Version: "1.2.3"})
	require.Equal(t, hosttools.Installed, tool.Check(context.Background(), "build").Status)
	tool.Fallback("build", ErrProtocol)
	state := tool.Check(context.Background(), "build")
	require.Equal(t, hosttools.Outdated, state.Status)
	require.Contains(t, state.Error, "protocol")
}
