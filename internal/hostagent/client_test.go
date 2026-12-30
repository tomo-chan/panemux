package hostagent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"panemux/internal/board"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
	"panemux/internal/hosttools"
)

func TestClientDetectsRPCStallAndProtocolMismatch(t *testing.T) {
	for _, test := range []struct {
		want     error
		name     string
		protocol int
	}{
		{name: "mismatch", protocol: Protocol + 1, want: ErrProtocol},
		{name: "stalled", protocol: Protocol, want: context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			go func() {
				_ = json.NewEncoder(server).Encode(Message{Op: "hello", Protocol: test.protocol})
				var req Request
				_ = json.NewDecoder(server).Decode(&req)
			}()
			stream, err := newStream(context.Background(), client, "remote", false)
			if test.protocol != Protocol {
				require.ErrorIs(t, err, test.want)
				return
			}
			require.NoError(t, err)
			defer stream.close()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			_, err = stream.observe(ctx)
			require.ErrorIs(t, err, test.want)
		})
	}
}

func TestClientPreservesMetadataAndReusesThenInvalidatesConnection(t *testing.T) {
	starts := 0
	tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		starts++
		return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}\n"), nil
	}), Source{})
	client := NewClient(tool, func(context.Context, host.Host, string, string) (net.Conn, error) {
		local, remote := net.Pipe()
		go serveSyntheticObservation(remote)
		return local, nil
	})
	defer client.Close()
	for range 2 {
		result, list, err := client.Observe(context.Background(), "remote", false)
		require.NoError(t, err)
		require.Equal(t, "remote", result.Name)
		require.Equal(t, "state-source", result.UnreadableStateFiles[0].SourceName)
		require.Len(t, list, 1)
		require.EqualValues(t, 99, list[0].Log.Size)
		require.WithinDuration(t, time.Now().Add(-time.Minute), *list[0].StartedAt, time.Second)
	}
	require.Equal(t, 1, starts)
	client.Forget("remote")
	_, _, err := client.Observe(context.Background(), "remote", false)
	require.NoError(t, err)
	require.Equal(t, 2, starts)
	client.Invalidate("remote")
	client.Close()
	_, _, err = client.Observe(context.Background(), "remote", false)
	require.Error(t, err)
}

func serveSyntheticObservation(conn net.Conn) {
	defer conn.Close()
	enc, dec := json.NewEncoder(conn), json.NewDecoder(conn)
	serverTime := time.Now().Add(-time.Hour)
	_ = enc.Encode(Message{Op: opHello, Protocol: Protocol, ServerTime: &serverTime})
	var req Request
	if dec.Decode(&req) != nil {
		return
	}
	at := time.Now().Add(-time.Hour)
	started := at.Add(-time.Minute)
	_ = enc.Encode(Message{Op: "snapshot", Protocol: Protocol, Host: domainagent.HostResult{Name: req.Host,
		Status: domainagent.HostOK, CollectedAt: &at,
		UnreadableStateFiles: []domainagent.UnreadableStateFile{{File: "state.json"}},
	},
		UnreadableNames: []string{"state-source"},
		Tasks:           []domainagent.Task{{StartedAt: &started}}, Logs: []*domainagent.LogVersion{{Size: 99}}})
	for dec.Decode(&req) == nil {
		if req.Op == opPing {
			_ = enc.Encode(Message{Op: "pong", Protocol: Protocol, ID: req.ID})
		}
	}
}

func TestClientFallsBackWithoutRepeatedStart(t *testing.T) {
	calls := 0
	tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		calls++
		return nil, errors.New("not installed")
	}), Source{})
	client := NewClient(tool, nil)
	defer client.Close()
	for range 2 {
		_, _, err := client.Observe(context.Background(), "remote", false)
		require.Error(t, err)
	}
	require.Equal(t, 1, calls)
}

func TestClientWriteRoundTrip(t *testing.T) {
	requests := make(chan Request, 1)
	client := NewClient(fixedStartTool(), func(context.Context, host.Host, string, string) (net.Conn, error) {
		local, remote := net.Pipe()
		go func() {
			defer remote.Close()
			enc, dec := json.NewEncoder(remote), json.NewDecoder(remote)
			_ = enc.Encode(Message{Op: opHello, Protocol: Protocol})
			var req Request
			if dec.Decode(&req) == nil {
				requests <- req
				_ = enc.Encode(Message{Op: opWriteResult, Protocol: Protocol, ID: req.ID})
			}
		}()
		return local, nil
	})
	defer client.Close()

	write := validBoardWriteRequest()
	require.NoError(t, client.Write(context.Background(), "remote", "destination-endpoint", write))
	select {
	case req := <-requests:
		require.Equal(t, opWrite, req.Op)
		require.NotZero(t, req.ID)
		require.NotNil(t, req.Write)
		require.Equal(t, write, *req.Write)
	case <-time.After(time.Second):
		t.Fatal("write request did not reach the agent")
	}
}

func TestClientWriteErrorKindsStayDistinguishable(t *testing.T) {
	t.Run("missing agent", func(t *testing.T) {
		tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
			return []byte("::panemux-agent\n{\"missing\":true}"), nil
		}), Source{})
		client := NewClient(tool, func(context.Context, host.Host, string, string) (net.Conn, error) {
			t.Fatal("a missing agent must not be dialed")
			return nil, nil
		})
		defer client.Close()
		require.ErrorIs(t, client.Write(context.Background(), "remote", "destination-endpoint", validBoardWriteRequest()),
			ErrMissing)
	})

	t.Run("dial failure is not missing", func(t *testing.T) {
		client := NewClient(fixedStartTool(), func(context.Context, host.Host, string, string) (net.Conn, error) {
			return nil, io.ErrClosedPipe
		})
		defer client.Close()
		err := client.Write(context.Background(), "remote", "destination-endpoint", validBoardWriteRequest())
		require.ErrorIs(t, err, io.ErrClosedPipe)
		require.NotErrorIs(t, err, ErrMissing)
	})

	t.Run("protocol mismatch", func(t *testing.T) {
		client := NewClient(fixedStartTool(), func(context.Context, host.Host, string, string) (net.Conn, error) {
			local, remote := net.Pipe()
			go func() {
				defer remote.Close()
				_ = json.NewEncoder(remote).Encode(Message{Op: opHello, Protocol: Protocol + 1})
			}()
			return local, nil
		})
		defer client.Close()
		require.ErrorIs(t, client.Write(context.Background(), "remote", "destination-endpoint", validBoardWriteRequest()),
			ErrProtocol)
	})
}

func TestClientWriteValidatesBeforeDialing(t *testing.T) {
	called := false
	client := NewClient(fixedStartTool(), func(context.Context, host.Host, string, string) (net.Conn, error) {
		called = true
		return nil, io.ErrClosedPipe
	})
	defer client.Close()
	write := validBoardWriteRequest()
	write.Body = "bad\x00body"
	require.ErrorIs(t, client.Write(context.Background(), "remote", "destination-endpoint", write),
		board.ErrUnsupportedMessage)
	require.False(t, called, "invalid input must be rejected before opening an agent channel")
}

func TestClientWriteRequiresAConfirmedEndpointForARemoteHost(t *testing.T) {
	started := false
	tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		started = true
		return nil, errors.New("agent startup must not run")
	}), Source{})
	client := NewClient(tool, nil)
	defer client.Close()

	err := client.Write(context.Background(), "remote", "", validBoardWriteRequest())
	require.ErrorContains(t, err, "confirmed destination endpoint is required for an agent write")
	require.False(t, started, "an unbound remote write must be rejected before agent startup")
}

func TestClientWriteSurfacesAgentError(t *testing.T) {
	client := NewClient(fixedStartTool(), func(context.Context, host.Host, string, string) (net.Conn, error) {
		local, remote := net.Pipe()
		go func() {
			defer remote.Close()
			enc, dec := json.NewEncoder(remote), json.NewDecoder(remote)
			_ = enc.Encode(Message{Op: opHello, Protocol: Protocol})
			var req Request
			if dec.Decode(&req) == nil {
				_ = enc.Encode(Message{Op: opWriteResult, Protocol: Protocol, ID: req.ID, Error: "write failed"})
			}
		}()
		return local, nil
	})
	defer client.Close()
	err := client.Write(context.Background(), "remote", "destination-endpoint", validBoardWriteRequest())
	require.ErrorContains(t, err, "write failed")
}

func TestClientWriteFailureBranches(t *testing.T) {
	t.Run("closed client", func(t *testing.T) {
		client := NewClient(fixedStartTool(), nil)
		client.Close()
		require.ErrorContains(t,
			client.Write(context.Background(), "remote", "destination-endpoint", validBoardWriteRequest()),
			"closed")
	})

	t.Run("invalid greeting", func(t *testing.T) {
		client := NewClient(fixedStartTool(), func(context.Context, host.Host, string, string) (net.Conn, error) {
			return faultConn{Reader: strings.NewReader("{\"protocol\":3,\"op\":\"pong\"}\n")}, nil
		})
		defer client.Close()
		require.ErrorContains(t,
			client.Write(context.Background(), "remote", "destination-endpoint", validBoardWriteRequest()),
			"invalid agent greeting")
	})

	t.Run("request write failure", func(t *testing.T) {
		client := NewClient(fixedStartTool(), func(context.Context, host.Host, string, string) (net.Conn, error) {
			return faultConn{Reader: strings.NewReader("{\"protocol\":3,\"op\":\"hello\"}\n"),
				writeErr: io.ErrClosedPipe}, nil
		})
		defer client.Close()
		err := client.Write(context.Background(), "remote", "destination-endpoint", validBoardWriteRequest())
		require.ErrorIs(t, err, io.ErrClosedPipe)
		require.ErrorContains(t, err, "send agent write")
	})

	t.Run("result EOF", func(t *testing.T) {
		client := NewClient(fixedStartTool(), func(context.Context, host.Host, string, string) (net.Conn, error) {
			return faultConn{Reader: strings.NewReader("{\"protocol\":3,\"op\":\"hello\"}\n")}, nil
		})
		defer client.Close()
		require.ErrorContains(t,
			client.Write(context.Background(), "remote", "destination-endpoint", validBoardWriteRequest()),
			"read agent write result")
	})

	t.Run("unexpected result", func(t *testing.T) {
		client := NewClient(fixedStartTool(), func(context.Context, host.Host, string, string) (net.Conn, error) {
			return faultConn{Reader: strings.NewReader("{\"protocol\":3,\"op\":\"hello\"}\n" +
				"{\"protocol\":3,\"op\":\"pong\",\"id\":1}\n")}, nil
		})
		defer client.Close()
		require.ErrorContains(t,
			client.Write(context.Background(), "remote", "destination-endpoint", validBoardWriteRequest()),
			"unexpected agent message")
	})
}

func newWritePipeClient(agent func(net.Conn)) (*Client, net.Conn) {
	local, remote := net.Pipe()
	go agent(remote)
	return NewClient(fixedStartTool(), func(context.Context, host.Host, string, string) (net.Conn, error) {
		return local, nil
	}), remote
}

func awaitWriteResult(t *testing.T, done <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(time.Second):
		t.Fatalf("canceled %s did not finish", what)
		return nil
	}
}

func TestClientWriteCancelWhileWaitingForGreeting(t *testing.T) {
	var remote net.Conn
	dialed := make(chan struct{})
	client := NewClient(fixedStartTool(), func(context.Context, host.Host, string, string) (net.Conn, error) {
		local, peer := net.Pipe()
		remote = peer
		close(dialed)
		return local, nil
	})
	defer client.Close()
	defer func() {
		if remote != nil {
			_ = remote.Close()
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- client.Write(ctx, "remote", "destination-endpoint", validBoardWriteRequest()) }()
	select {
	case <-dialed:
	case <-time.After(time.Second):
		t.Fatal("client did not dial the agent")
	}
	cancel()
	require.ErrorIs(t, awaitWriteResult(t, done, "greeting wait"), context.Canceled)
}

func TestClientWriteCancelWhileWritingRequest(t *testing.T) {
	greetingRead := make(chan struct{})
	client, remote := newWritePipeClient(func(conn net.Conn) {
		if err := json.NewEncoder(conn).Encode(Message{Op: opHello, Protocol: Protocol}); err == nil {
			close(greetingRead)
		}
	})
	defer client.Close()
	defer remote.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- client.Write(ctx, "remote", "destination-endpoint", validBoardWriteRequest()) }()
	select {
	case <-greetingRead:
	case <-time.After(time.Second):
		t.Fatal("client did not read the agent greeting")
	}
	cancel()
	err := awaitWriteResult(t, done, "request write")
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "send agent write")
}

func TestClientWriteCancelWhileReadingResult(t *testing.T) {
	requestRead := make(chan struct{})
	client, remote := newWritePipeClient(func(conn net.Conn) {
		enc, dec := json.NewEncoder(conn), json.NewDecoder(conn)
		if enc.Encode(Message{Op: opHello, Protocol: Protocol}) != nil {
			return
		}
		var req Request
		if dec.Decode(&req) == nil {
			close(requestRead)
		}
	})
	defer client.Close()
	defer remote.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- client.Write(ctx, "remote", "destination-endpoint", validBoardWriteRequest()) }()
	select {
	case <-requestRead:
	case <-time.After(time.Second):
		t.Fatal("agent did not read the write request")
	}
	cancel()
	err := awaitWriteResult(t, done, "result read")
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "read agent write result")
}

func TestClientObserveFailsClosedWithoutAConfirmedEndpoint(t *testing.T) {
	tool := NewTool(unscopedInputFunc(func(context.Context, host.Host, string, io.Reader,
		...string) ([]byte, error) {
		return nil, errors.New("host input must not run without a confirmed endpoint")
	}), Source{})
	client := NewClient(tool, nil)
	defer client.Close()

	_, _, err := client.Observe(context.Background(), "remote", false)
	require.ErrorContains(t, err, "confirmed endpoint unavailable")
}

func TestClientObservationLanesAndDialAreEndpointScoped(t *testing.T) {
	input := &endpointSwitchingInput{endpoint: "endpoint-a", run: func(_, _ string) ([]byte, error) {
		return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
	}}
	tool := NewTool(input, Source{})
	var dialEndpoints []string
	client := NewClient(tool, func(_ context.Context, _ host.Host, _, endpoint string) (net.Conn, error) {
		dialEndpoints = append(dialEndpoints, endpoint)
		local, remote := net.Pipe()
		go serveSyntheticObservation(remote)
		return local, nil
	})
	defer client.Close()

	_, _, err := client.Observe(context.Background(), "remote", false)
	require.NoError(t, err)
	input.endpoint = "endpoint-b"
	_, _, err = client.Observe(context.Background(), "remote", false)
	require.NoError(t, err)

	require.Equal(t, []string{"endpoint-a", "endpoint-b"}, dialEndpoints,
		"each endpoint must get its own observation lane and streamlocal dial")
	require.Equal(t, []string{"endpoint-a", "endpoint-b"}, input.endpointCalls,
		"each observation startup probe must run on its confirmed endpoint")
}

func TestObservationFallbackDoesNotCrossEndpointReplacement(t *testing.T) {
	input := &endpointSwitchingInput{endpoint: "endpoint-a", run: func(_, script string) ([]byte, error) {
		if script == checkScript {
			return []byte("::panemux-agent\n{\"version\":\"dev\",\"protocol\":3}"), nil
		}
		return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
	}}
	tool := NewTool(input, Source{})
	client := NewClient(tool, func(context.Context, host.Host, string, string) (net.Conn, error) {
		return nil, io.ErrClosedPipe
	})
	defer client.Close()

	_, _, err := client.Observe(context.Background(), "remote", false)
	require.ErrorIs(t, err, io.ErrClosedPipe)
	input.endpoint = "endpoint-b"
	state := tool.Check(context.Background(), "remote")

	require.Equal(t, hosttools.Installed, state.Status)
	require.Empty(t, state.Error, "endpoint A's observation failure must not annotate endpoint B")
}
