package hostagent

import (
	"context"
	"errors"
	"io"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/host"
	"panemux/internal/hosttools"
)

func TestToolCheckAndStartRejectBadReplies(t *testing.T) {
	for _, test := range []struct {
		body    string
		failure error
		status  hosttools.Status
	}{
		{body: "", failure: io.ErrClosedPipe, status: hosttools.Unknown},
		{body: "invalid", status: hosttools.Invalid},
		{body: "::panemux-agent\n{}", status: hosttools.Outdated},
		{body: "::panemux-agent\n{\"version\":\"dev\",\"protocol\":3}", status: hosttools.Installed},
	} {
		tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
			return []byte(test.body), test.failure
		}), Source{})
		require.Equal(t, test.status, tool.Check(context.Background(), "").Status)
		_, err := tool.start(context.Background(), "")
		require.Error(t, err)
	}
	tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		t.Fatal("canceled admission executed a script")
		return nil, nil
	}), Source{})
	gate := make(chan struct{}, 1)
	gate <- struct{}{}
	tool.startLocks[""] = gate
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := tool.start(ctx, "")
	require.ErrorIs(t, err, context.Canceled)
}

func TestToolInstallFailsBeforeOrDuringTransferWithoutClearingDisabledState(t *testing.T) {
	failure := errors.New("transfer unavailable")
	for _, stage := range []string{"platform", "acquire", "transfer"} {
		t.Run(stage, func(t *testing.T) {
			source := scriptRelease(t, "binary")
			if stage == "acquire" {
				source.Fetch = func(context.Context, string) ([]byte, error) { return nil, failure }
			}
			changed := 0
			tool := NewTool(inputFunc(func(_ context.Context, _ host.Host, script string, _ io.Reader,
				_ ...string) ([]byte, error) {
				if script == platformScript {
					if stage == "platform" {
						return []byte("::panemux-agent\ninvalid"), nil
					}
					platform := map[string]string{"darwin": "Darwin", "linux": "Linux"}[runtime.GOOS]
					arch := map[string]string{"arm64": "arm64", "amd64": "x86_64"}[runtime.GOARCH]
					return []byte("::panemux-agent\n" + platform + "\n" + arch + "\n"), nil
				}
				return nil, failure
			}), source)
			tool.stopped[stateKey("", "")] = true
			tool.Changed = func(host.Host) { changed++ }
			_, err := tool.Install(context.Background(), "")
			require.Error(t, err)
			require.False(t, tool.enabled(stateKey("", "")))
			if stage == "transfer" {
				require.Equal(t, 1, changed)
			} else {
				require.Zero(t, changed)
			}
		})
	}
}

func TestToolEnableClearsOnlySelectedHostErrorsAndInvalidatesStreams(t *testing.T) {
	tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		return []byte("::panemux-agent\n{\"version\":\"dev\",\"protocol\":3}"), nil
	}), Source{})
	tool.observationFallback("target", "test-endpoint", true, ErrProtocol)
	tool.observationFallback("other", "test-endpoint", false, io.ErrClosedPipe)
	require.Equal(t, hosttools.Outdated, tool.Check(context.Background(), "target").Status)
	changed := []host.Host{}
	tool.Changed = func(h host.Host) { changed = append(changed, h) }
	state, err := tool.Enable(context.Background(), "target")
	require.NoError(t, err)
	require.Empty(t, state.Error)
	require.Contains(t, tool.Check(context.Background(), "other").Error, io.ErrClosedPipe.Error())
	require.NoError(t, tool.Stop(context.Background(), "target"))
	require.Equal(t, []host.Host{"target", "target"}, changed)
}
