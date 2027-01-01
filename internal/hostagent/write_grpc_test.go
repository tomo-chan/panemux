package hostagent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/homedir"
	"panemux/internal/host"
	"panemux/internal/hostagent/hostagentpb"
	"panemux/internal/relay"
)

func validRelayWrite() relay.Write {
	return relay.Write{
		Source: relay.Source{Host: "ssh:build", Team: "panemux", RowID: "row-1"},
		Team:   "panemux", From: "worker@ssh:build", To: "orch", Body: "payload",
	}
}

func serveWriteTestServer(t *testing.T, write func(context.Context, relay.Write) error) string {
	t.Helper()
	server := NewServer(ServerOptions{
		Collect:  func(context.Context, bool) domainagent.Observation { return nil },
		Write:    write,
		Interval: time.Hour,
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("test agent server did not stop")
		}
	})
	return listener.Addr().String()
}

func writeTestRPC(t *testing.T, address string) hostagentpb.HostAgentClient {
	t.Helper()
	return hostagentpb.NewHostAgentClient(grpcTestConn(t, address))
}

func TestWriteRelayMessageCarriesMaximumBody(t *testing.T) {
	received := make(chan int, 1)
	address := serveWriteTestServer(t, func(_ context.Context, write relay.Write) error {
		received <- len(write.Body)
		return nil
	})
	rpc := writeTestRPC(t, address)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	body := strings.Repeat("x", relay.MaxBodyBytes)
	_, err := rpc.WriteRelayMessage(ctx, &hostagentpb.RelayWriteRequest{
		SourceHost: "ssh:build", SourceTeam: "panemux", SourceRowId: "row-1",
		Team: "panemux", From: "worker@ssh:build", To: "orch", Body: body,
	})
	require.NoError(t, err)
	select {
	case got := <-received:
		assert.Equal(t, len(body), got)
	case <-time.After(2 * time.Second):
		t.Fatal("write handler did not run")
	}
}

func TestWriteRelayMessageDeliversValidatedWrite(t *testing.T) {
	received := make(chan relay.Write, 1)
	address := serveWriteTestServer(t, func(_ context.Context, write relay.Write) error {
		received <- write
		return nil
	})
	rpc := writeTestRPC(t, address)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := rpc.WriteRelayMessage(ctx, &hostagentpb.RelayWriteRequest{
		SourceHost: "ssh:build", SourceTeam: "panemux", SourceRowId: "row-1",
		Team: "panemux", From: "worker@ssh:build", To: "orch", Body: "payload",
	})
	require.NoError(t, err)
	select {
	case write := <-received:
		assert.Equal(t, validRelayWrite(), write)
	case <-time.After(2 * time.Second):
		t.Fatal("write handler did not run")
	}
}

func TestWriteRelayMessageRejectsInvalidShapeBeforeHandler(t *testing.T) {
	called := false
	address := serveWriteTestServer(t, func(context.Context, relay.Write) error {
		called = true
		return nil
	})
	rpc := writeTestRPC(t, address)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, test := range []struct { //nolint:govet // fieldalignment: test-only table grouped by use
		name   string
		mutate func(*hostagentpb.RelayWriteRequest)
	}{
		{name: "empty row id", mutate: func(r *hostagentpb.RelayWriteRequest) { r.SourceRowId = "" }},
		{name: "id team mismatch", mutate: func(r *hostagentpb.RelayWriteRequest) {
			r.SourceTeam = "other"
		}},
		{name: "NUL body", mutate: func(r *hostagentpb.RelayWriteRequest) { r.Body = "bad\x00body" }},
		{name: "empty body", mutate: func(r *hostagentpb.RelayWriteRequest) { r.Body = "\n" }},
		{name: "body over relay limit", mutate: func(r *hostagentpb.RelayWriteRequest) {
			r.Body = strings.Repeat("x", relay.MaxBodyBytes+1)
		}},
		{name: "invalid team", mutate: func(r *hostagentpb.RelayWriteRequest) {
			r.Team = "bad/team"
			r.SourceTeam = "bad/team"
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := &hostagentpb.RelayWriteRequest{
				SourceHost: "ssh:build", SourceTeam: "panemux", SourceRowId: "row-1",
				Team: "panemux", From: "worker@ssh:build", To: "orch", Body: "payload",
			}
			test.mutate(req)
			_, err := rpc.WriteRelayMessage(ctx, req)
			require.Equal(t, codes.InvalidArgument, status.Code(err), err)
		})
	}
	assert.False(t, called, "shape violations must never reach the sink")
}

func TestWriteRelayMessageMapsHandlerErrors(t *testing.T) {
	for _, test := range []struct { //nolint:govet // fieldalignment: test-only table grouped by use
		name string
		err  error
		code codes.Code
	}{
		{name: "invalid write", err: fmt.Errorf("rejected: %w", relay.ErrInvalidWrite), code: codes.InvalidArgument},
		{name: "transient sink failure", err: errors.New("send.sh failed"), code: codes.Unavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			address := serveWriteTestServer(t, func(context.Context, relay.Write) error { return test.err })
			rpc := writeTestRPC(t, address)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, err := rpc.WriteRelayMessage(ctx, &hostagentpb.RelayWriteRequest{
				SourceHost: "ssh:build", SourceTeam: "panemux", SourceRowId: "row-1",
				Team: "panemux", From: "worker@ssh:build", To: "orch", Body: "payload",
			})
			require.Equal(t, test.code, status.Code(err), err)
		})
	}
}

func TestWriteRelayMessageWithoutSinkIsUnimplemented(t *testing.T) {
	server := NewServer(ServerOptions{
		Collect:  func(context.Context, bool) domainagent.Observation { return nil },
		Interval: time.Hour,
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()
	defer func() { cancel(); <-done }()
	rpc := writeTestRPC(t, listener.Addr().String())
	callCtx, cancelCall := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelCall()
	_, err = rpc.WriteRelayMessage(callCtx, &hostagentpb.RelayWriteRequest{
		SourceHost: "ssh:build", SourceTeam: "panemux", SourceRowId: "row-1",
		Team: "panemux", From: "worker@ssh:build", To: "orch", Body: "payload",
	})
	require.Equal(t, codes.Unimplemented, status.Code(err), err)
}

type writeClientInput struct {
	socket   string
	protocol int32
	missing  bool
}

func (in writeClientInput) run(
	_ context.Context, _ host.Host, script string, _ io.Reader, _ ...string,
) ([]byte, error) {
	switch script {
	case checkScript:
		if in.missing {
			return []byte("::panemux-agent\n{\"missing\":true}\n"), nil
		}
		protocol := in.protocol
		if protocol == 0 {
			protocol = Protocol
		}
		return fmt.Appendf(nil, "::panemux-agent\n{\"version\":\"dev\",\"protocol\":%d}\n", protocol), nil
	case startScript:
		if in.missing {
			return []byte("::panemux-agent\n{\"missing\":true}\n"), nil
		}
		return fmt.Appendf(nil, "::panemux-agent\n{\"socket\":%q}\n", in.socket), nil
	default:
		return nil, errors.New("unexpected agent script")
	}
}

type inputRunnerFunc func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error)

func (f inputRunnerFunc) RunInput(
	ctx context.Context, h host.Host, script string, in io.Reader, args ...string,
) ([]byte, error) {
	return f(ctx, h, script, in, args...)
}

func writeTestClient(address string, input writeClientInput) (*Client, func()) {
	tool := NewTool(inputRunnerFunc(input.run), Source{})
	client := NewClient(tool, func(ctx context.Context, _ host.Host, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", address)
	})
	return client, client.Close
}

func TestClientWriteMessageRoundTrip(t *testing.T) {
	received := make(chan relay.Write, 1)
	address := serveWriteTestServer(t, func(_ context.Context, write relay.Write) error {
		received <- write
		return nil
	})
	client, closeClient := writeTestClient(address, writeClientInput{socket: "/runtime/demo/agent.sock"})
	defer closeClient()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, client.WriteMessage(ctx, host.Host("dev"), validRelayWrite()))
	select {
	case write := <-received:
		assert.Equal(t, validRelayWrite(), write)
	case <-time.After(2*time.Second - 100*time.Millisecond):
		t.Fatal("write handler did not run")
	}
}

func TestClientWriteMessageClassifiesPermanentFailures(t *testing.T) {
	t.Run("missing agent", func(t *testing.T) {
		address := serveWriteTestServer(t, func(context.Context, relay.Write) error { return nil })
		client, closeClient := writeTestClient(address, writeClientInput{missing: true})
		defer closeClient()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err := client.WriteMessage(ctx, host.Host("dev"), validRelayWrite())
		require.ErrorIs(t, err, ErrWriterUnavailable)
		require.ErrorIs(t, err, ErrMissing)
	})
	t.Run("unimplemented write RPC", func(t *testing.T) {
		server := NewServer(ServerOptions{
			Collect:  func(context.Context, bool) domainagent.Observation { return nil },
			Interval: time.Hour,
		})
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		serveCtx, cancelServe := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- server.Serve(serveCtx, listener) }()
		defer func() { cancelServe(); <-done }()
		client, closeClient := writeTestClient(listener.Addr().String(), writeClientInput{socket: "/runtime/demo/agent.sock"})
		defer closeClient()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err = client.WriteMessage(ctx, host.Host("dev"), validRelayWrite())
		require.ErrorIs(t, err, ErrWriterUnavailable)
	})
	t.Run("invalid write answer", func(t *testing.T) {
		address := serveWriteTestServer(t, func(context.Context, relay.Write) error {
			return fmt.Errorf("store rejected it: %w", relay.ErrInvalidWrite)
		})
		client, closeClient := writeTestClient(address, writeClientInput{socket: "/runtime/demo/agent.sock"})
		defer closeClient()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		err := client.WriteMessage(ctx, host.Host("dev"), validRelayWrite())
		require.ErrorIs(t, err, relay.ErrInvalidWrite)
		require.NotErrorIs(t, err, ErrWriterUnavailable)
	})
}

func TestClientWriteMessageTransientFailureIsNotWriterUnavailable(t *testing.T) {
	address := serveWriteTestServer(t, func(context.Context, relay.Write) error {
		return errors.New("store locked")
	})
	client, closeClient := writeTestClient(address, writeClientInput{socket: "/runtime/demo/agent.sock"})
	defer closeClient()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := client.WriteMessage(ctx, host.Host("dev"), validRelayWrite())
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrWriterUnavailable)
	require.NotErrorIs(t, err, relay.ErrInvalidWrite)
}

func TestClientWriteMessageRejectsInvalidInputBeforeDialing(t *testing.T) {
	dialed := false
	tool := NewTool(inputRunnerFunc(writeClientInput{socket: "/x"}.run), Source{})
	client := NewClient(tool, func(ctx context.Context, _ host.Host, _ string) (net.Conn, error) {
		dialed = true
		return nil, errors.New("unexpected dial")
	})
	defer client.Close()
	write := validRelayWrite()
	write.Body = "bad\x00body"
	err := client.WriteMessage(context.Background(), host.Host("dev"), write)
	require.ErrorIs(t, err, relay.ErrInvalidWrite)
	assert.False(t, dialed, "invalid input must be rejected before any connection attempt")
}

func TestClientWriteMessageTransientStartFailureIsNotWriterUnavailable(t *testing.T) {
	tool := NewTool(inputRunnerFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		return nil, errors.New("agent control unavailable")
	}), Source{})
	client := NewClient(tool, func(context.Context, host.Host, string) (net.Conn, error) {
		return nil, errors.New("unexpected dial")
	})
	defer client.Close()

	err := client.WriteMessage(context.Background(), host.Host("dev"), validRelayWrite())
	require.ErrorContains(t, err, "agent control unavailable")
	require.NotErrorIs(t, err, ErrWriterUnavailable)
}

func TestClientWriteMessageConnectionFailureIsNotWriterUnavailable(t *testing.T) {
	tool := NewTool(inputRunnerFunc(writeClientInput{socket: "/runtime/demo/agent.sock"}.run), Source{})
	client := NewClient(tool, func(context.Context, host.Host, string) (net.Conn, error) {
		return nil, errors.New("agent socket unavailable")
	})
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := client.WriteMessage(ctx, host.Host("dev"), validRelayWrite())
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrWriterUnavailable)
}

func TestRelaySinkCompositionConstructsLazily(t *testing.T) {
	t.Run("construction succeeds", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", "")
		homedir.SetForTest(t, t.TempDir())
		sink := agentRelaySink()
		require.NotNil(t, sink)
		err := sink.Write(context.Background(), relay.Write{})
		require.ErrorIs(t, err, relay.ErrInvalidWrite,
			"validation after construction proves the lazy file sink was built without invoking its transport")
	})

	t.Run("state path failure is cached as the construction error", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", "")
		homedir.SetFailingForTest(t, errors.New("home unavailable"))
		sink := agentRelaySink()
		require.NotNil(t, sink)
		err := sink.Write(context.Background(), validRelayWrite())
		require.ErrorContains(t, err, "home unavailable")
	})
}
