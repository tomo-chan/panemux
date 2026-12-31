package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"panemux/internal/app"
	"panemux/internal/host"
	"panemux/internal/hostagent"
	"panemux/internal/hostagent/hostagentpb"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
	"panemux/internal/relay"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type agentInputFunc func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error)

func (f agentInputFunc) RunInput(ctx context.Context, h host.Host, s string, r io.Reader,
	args ...string) ([]byte, error) {
	return f(ctx, h, s, r, args...)
}

type acceptingAgentConn struct {
	peer net.Conn
	stubTaskConn
}

func (c *acceptingAgentConn) DialUnix(context.Context, string) (net.Conn, error) {
	local, peer := net.Pipe()
	c.peer = peer
	return local, nil
}

func writeAdmissionAgentTool() *hostagent.Tool {
	return hostagent.NewTool(agentInputFunc(func(_ context.Context, _ host.Host, script string, _ io.Reader,
		_ ...string) ([]byte, error) {
		switch {
		case strings.Contains(script, `"$bin" version`):
			return fmt.Appendf(nil, "::panemux-agent\n{\"version\":\"dev\",\"protocol\":%d}", hostagent.Protocol), nil
		case strings.Contains(script, `"$bin" start`):
			return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
		default:
			return nil, errors.New("unexpected agent script")
		}
	}), hostagent.Source{})
}

func TestAgentDialAndObservationPorts(t *testing.T) {
	pool := hostexec.New(hostexec.Options{Hosts: func() []string { return []string{"remote"} },
		Dial: func(string) (hostexec.Conn, error) { return &stubTaskConn{}, nil }})
	defer pool.Close()
	h := &Handler{execution: pool}
	_, err := h.dialHostAgent(context.Background(), "absent", "/runtime/demo/agent.sock")
	require.Error(t, err)
	_, err = h.dialHostAgent(context.Background(), "remote", "/runtime/demo/agent.sock")
	require.ErrorContains(t, err, "unavailable")
	good := &acceptingAgentConn{}
	other := hostexec.New(hostexec.Options{Hosts: func() []string { return []string{"remote"} },
		Dial: func(string) (hostexec.Conn, error) { return good, nil }})
	defer other.Close()
	h.execution = other
	stream, err := h.dialHostAgent(context.Background(), "remote", "/runtime/demo/agent.sock")
	require.NoError(t, err)
	require.NoError(t, stream.Close())
	require.NoError(t, good.peer.Close())
	tool := writeAdmissionAgentTool()
	h.hostTools = hosttools.New(hosttools.Options{Hosts: func() []string { return []string{"remote"} },
		Tools: map[hosttools.ID]hosttools.Tool{hosttools.AgentTool: tool}})
	defer h.hostTools.Close()
	listener := serveObservationAgentRPCs(t)
	h.hostAgent = hostagent.NewClient(tool, listener.dial)
	defer h.hostAgent.Close()
	result, _, err := h.observeHostAgent(context.Background(), "remote", false)
	require.NoError(t, err)
	require.Equal(t, app.HostOK, result.Status)
	_, _, err = h.observeHostAgent(context.Background(), "absent", false)
	require.Error(t, err)
}

type agentPipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newAgentPipeListener() *agentPipeListener {
	return &agentPipeListener{conns: make(chan net.Conn, 4), closed: make(chan struct{})}
}
func (l *agentPipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *agentPipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}
func (*agentPipeListener) Addr() net.Addr { return &net.UnixAddr{Net: "unix"} }
func (l *agentPipeListener) dial(context.Context, host.Host, string) (net.Conn, error) {
	local, peer := net.Pipe()
	select {
	case l.conns <- peer:
		return local, nil
	case <-l.closed:
		_ = local.Close()
		_ = peer.Close()
		return nil, net.ErrClosed
	}
}

type observationAgentRPCs struct {
	hostagentpb.UnimplementedHostAgentServer
}

func (observationAgentRPCs) Hello(context.Context, *hostagentpb.HelloRequest) (*hostagentpb.HelloResponse, error) {
	return &hostagentpb.HelloResponse{Protocol: hostagent.Protocol, ServerTime: timestamppb.Now()}, nil
}
func (observationAgentRPCs) Subscribe(
	req *hostagentpb.SubscribeRequest, stream hostagentpb.HostAgent_SubscribeServer,
) error {
	if err := stream.Send(&hostagentpb.Snapshot{Host: &hostagentpb.HostResult{
		Name: req.GetHost(), Status: string(app.HostOK), CollectedAt: timestamppb.Now(),
	}}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return nil
}
func (observationAgentRPCs) Ping(_ context.Context, req *hostagentpb.PingRequest) (*hostagentpb.Pong, error) {
	return &hostagentpb.Pong{Id: req.GetId(), ObservedAt: timestamppb.Now()}, nil
}

func (observationAgentRPCs) WriteRelayMessage(
	context.Context, *hostagentpb.RelayWriteRequest,
) (*hostagentpb.RelayWriteResponse, error) {
	return &hostagentpb.RelayWriteResponse{}, nil
}

func serveObservationAgentRPCs(t *testing.T) *agentPipeListener {
	t.Helper()
	listener := newAgentPipeListener()
	server := grpc.NewServer()
	hostagentpb.RegisterHostAgentServer(server, observationAgentRPCs{})
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("observation agent test server did not stop")
		}
	})
	return listener
}

func TestWriteRelayMessageAdmissionAndDelivery(t *testing.T) {
	tool := writeAdmissionAgentTool()
	service := hosttools.New(hosttools.Options{Hosts: func() []string { return []string{"remote"} },
		Tools: map[hosttools.ID]hosttools.Tool{hosttools.AgentTool: tool}})
	defer service.Close()
	listener := serveObservationAgentRPCs(t)
	client := hostagent.NewClient(tool, listener.dial)
	defer client.Close()
	h := &Handler{hostTools: service, hostAgent: client}
	write := relay.Write{
		Source: relay.Source{Host: "ssh:build", Team: "panemux", RowID: "row-1"},
		Team:   "panemux", From: "worker@ssh:build", To: "orch", Body: "payload",
	}

	err := h.WriteRelayMessage(context.Background(), host.Host("absent"), write)
	require.ErrorContains(t, err, "admit host agent call")

	invalid := write
	invalid.Body = ""
	err = h.WriteRelayMessage(context.Background(), host.Host("remote"), invalid)
	require.ErrorContains(t, err, "write host agent relay message")

	require.NoError(t, h.WriteRelayMessage(context.Background(), host.Host("remote"), write))
}

type failingAgentTool struct {
	hosts   *[]string
	stopErr error
}

func (*failingAgentTool) Check(context.Context, host.Host) hosttools.State {
	return hosttools.State{Status: hosttools.Installed}
}
func (*failingAgentTool) Install(context.Context, host.Host) (hosttools.State, error) {
	return hosttools.State{}, io.ErrClosedPipe
}
func (f *failingAgentTool) Stop(context.Context, host.Host) error {
	if f.hosts != nil {
		*f.hosts = nil
	}
	return f.stopErr
}
func (f *failingAgentTool) Remove(context.Context, host.Host) error { return f.stopErr }

func TestAgentLifecycleHTTPFailures(t *testing.T) {
	h, _ := codexHookHandler(t, "")
	names := []string{"remote"}
	tool := &failingAgentTool{stopErr: io.ErrClosedPipe}
	h.hostTools.Close()
	h.hostTools = hosttools.New(hosttools.Options{Hosts: func() []string { return names },
		Tools: map[hosttools.ID]hosttools.Tool{hosttools.AgentTool: tool}})
	for _, body := range []string{`{"host":"remote","action":"install"}`, `{"host":"remote","action":"stop"}`} {
		w := httptest.NewRecorder()
		h.PostHostAgent(w, httptest.NewRequest("POST", "/api/hosts/agent", strings.NewReader(body)))
		require.Equal(t, 502, w.Code)
	}
	tool.stopErr = nil
	tool.hosts = &names
	w := httptest.NewRecorder()
	h.PostHostAgent(w, httptest.NewRequest("POST", "/api/hosts/agent",
		strings.NewReader(`{"host":"remote","action":"stop"}`)))
	require.Equal(t, 502, w.Code, "host removed during stop must not report a successful status check")
}
