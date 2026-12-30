package hostagent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
)

func fixedStartTool() *Tool {
	return NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
	}), Source{})
}

func TestClientReportsUnavailableChannelsAndCollectionErrors(t *testing.T) {
	for _, mode := range []string{"no-dialer", "dial-error", "protocol", "broken-stream", "collection-error"} {
		t.Run(mode, func(t *testing.T) {
			tool := fixedStartTool()
			var dial func(context.Context, host.Host, string, string) (net.Conn, error)
			if mode == "dial-error" {
				dial = func(context.Context, host.Host, string, string) (net.Conn, error) { return nil, io.ErrClosedPipe }
			}
			if mode == "protocol" {
				dial = func(context.Context, host.Host, string, string) (net.Conn, error) {
					local, remote := net.Pipe()
					go func() {
						defer remote.Close()
						_ = json.NewEncoder(remote).Encode(Message{Protocol: Protocol + 1, Op: opHello})
					}()
					return local, nil
				}
			}
			client := NewClient(tool, dial)
			defer client.Close()
			if mode == "broken-stream" || mode == "collection-error" {
				lane, err := client.lane(clientKey{host: "remote", endpoint: "test-endpoint"})
				require.NoError(t, err)
				state := &stream{conn: faultConn{Reader: strings.NewReader(""), writeErr: io.ErrClosedPipe},
					changed: make(chan struct{})}
				if mode == "collection-error" {
					state.conn = faultConn{Reader: strings.NewReader("")}
					state.pong = 1
					state.latest = &Message{Host: domainagent.HostResult{Status: domainagent.HostError, Error: "collection failed"}}
				}
				lane.stream = state
			}
			_, _, err := client.Observe(context.Background(), "remote", false)
			require.Error(t, err)
		})
	}
}

func TestPingAndGreetingRespectApplicationCancellation(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err := newStream(ctx, local, "", false)
	require.Error(t, err)
	for _, alreadyCanceled := range []bool{true, false} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		if alreadyCanceled {
			cancel()
		}
		s := &stream{conn: faultConn{Reader: strings.NewReader("")}, changed: make(chan struct{})}
		require.Error(t, s.ping(ctx))
		cancel()
	}
}

func TestLocalAgentUsesValidatedSocket(t *testing.T) {
	path := isolatedRuntime(t)
	listener, err := listen(path)
	require.NoError(t, err)
	service := newObservationTestService(func(_ context.Context, script string) ([]byte, error) {
		return syntheticCollection(script), nil
	}, nil)
	defer service.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- NewServer(ServerOptions{Collect: observeLocal(service)}).Serve(ctx, listener) }()
	defer func() { cancel(); require.NoError(t, <-done) }()
	tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		data, _ := json.Marshal(struct {
			Socket string `json:"socket"`
		}{path})
		return append([]byte("::panemux-agent\n"), data...), nil
	}), Source{})
	client := NewClient(tool, nil)
	defer client.Close()
	result, _, err := client.Observe(context.Background(), "", false)
	require.NoError(t, err)
	require.Equal(t, domainagent.HostOK, result.Status)
}

type trackedCloseConn struct {
	faultConn
	closed chan struct{}
}

func (c trackedCloseConn) Close() error {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	return nil
}

func TestIdleExpiryClosesOnlyIdleAdmittedStreams(t *testing.T) {
	require.Equal(t, 5*time.Second, idleSweepEvery, "the production sweep interval")
	saved := idleSweepEvery
	idleSweepEvery = 50 * time.Millisecond
	t.Cleanup(func() { idleSweepEvery = saved })
	client := NewClient(fixedStartTool(), nil)
	defer client.Close()
	lane, err := client.lane(clientKey{host: "idle", endpoint: "test-endpoint"})
	require.NoError(t, err)
	closed := make(chan struct{})
	lane.stream = &stream{conn: trackedCloseConn{closed: closed}}
	lane.usedAt = time.Now().Add(-time.Minute)
	busy, err := client.lane(clientKey{host: "busy", endpoint: "test-endpoint"})
	require.NoError(t, err)
	busy.mu.Lock()
	defer busy.mu.Unlock()
	select {
	case <-closed:
	case <-time.After(6 * time.Second):
		t.Fatal("idle stream was retained")
	}
}

func TestInvalidRuntimePathsFailAllLifecycleOperations(t *testing.T) {
	isolatedRuntime(t)
	t.Setenv("XDG_RUNTIME_DIR", "relative")
	require.Error(t, ServeLocal(context.Background(), NewServer(ServerOptions{})))
	_, err := Start(context.Background())
	require.Error(t, err)
	require.Error(t, Stop(context.Background()))
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	system.mkdirAll = func(string, os.FileMode) error { return errors.New("directory unavailable") }
	_, err = Start(context.Background())
	require.Error(t, err)
	require.Error(t, retireStoppedSocket("relative", io.ErrClosedPipe))
}
