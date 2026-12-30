package api

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"panemux/internal/app"
	"panemux/internal/host"
	"panemux/internal/hostagent"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"

	"github.com/stretchr/testify/require"
)

type agentInputFunc func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error)

func (f agentInputFunc) RunInput(ctx context.Context, h host.Host, s string, r io.Reader,
	args ...string) ([]byte, error) {
	return f(ctx, h, s, r, args...)
}

func (f agentInputFunc) RunInputEndpoint(ctx context.Context, h host.Host, _ string, s string, r io.Reader,
	args ...string) ([]byte, error) {
	return f(ctx, h, s, r, args...)
}

func (agentInputFunc) EndpointIdentity(string) (string, bool) { return "test-endpoint", true }

type acceptingAgentConn struct {
	peer net.Conn
	stubTaskConn
}

func (c *acceptingAgentConn) DialUnix(context.Context, string) (net.Conn, error) {
	local, peer := net.Pipe()
	c.peer = peer
	return local, nil
}

type endpointAgentConn struct { //nolint:govet // fieldalignment: test fake fields are grouped by use
	stubTaskConn
	writes   chan hostagent.WriteRequest
	identity string
	mu       sync.Mutex
	runs     int
	dials    int
}

func newEndpointAgentConn(identity string, writes chan hostagent.WriteRequest) *endpointAgentConn {
	return &endpointAgentConn{identity: identity, writes: writes}
}

func (c *endpointAgentConn) EndpointIdentity() string { return c.identity }

func (c *endpointAgentConn) Run(context.Context, string, io.Reader) ([]byte, error) {
	c.mu.Lock()
	c.runs++
	c.mu.Unlock()
	return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
}

func (c *endpointAgentConn) DialUnix(context.Context, string) (net.Conn, error) {
	c.mu.Lock()
	c.dials++
	c.mu.Unlock()
	local, peer := net.Pipe()
	go func() {
		defer peer.Close()
		enc, dec := json.NewEncoder(peer), json.NewDecoder(peer)
		if enc.Encode(hostagent.Message{Op: "hello", Protocol: hostagent.Protocol}) != nil {
			return
		}
		var req hostagent.Request
		if dec.Decode(&req) == nil && req.Write != nil {
			c.writes <- *req.Write
			_ = enc.Encode(hostagent.Message{Op: "write_result", Protocol: hostagent.Protocol, ID: req.ID})
		}
	}()
	return local, nil
}

func (c *endpointAgentConn) counts() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.runs, c.dials
}

func TestWriteHostAgentRejectsEndpointReplacementBeforeWriteBytes(t *testing.T) {
	writes := make(chan hostagent.WriteRequest, 1)
	endpointA := newEndpointAgentConn("endpoint-a", writes)
	endpointB := newEndpointAgentConn("endpoint-b", writes)
	endpoints := []*endpointAgentConn{endpointA, endpointB}
	dials := 0
	pool := hostexec.New(hostexec.Options{Hosts: func() []string { return []string{"dev"} },
		Dial: func(string) (hostexec.Conn, error) {
			conn := endpoints[dials]
			dials++
			return conn, nil
		}})
	defer pool.Close()
	tool := hostagent.NewTool(pool, hostagent.Source{})
	h := &Handler{execution: pool}
	h.hostAgent = hostagent.NewClient(tool, h.dialHostAgent)
	defer h.hostAgent.Close()
	h.hostTools = hosttools.New(hosttools.Options{Hosts: func() []string { return []string{"dev"} },
		Tools: map[hosttools.ID]hosttools.Tool{hosttools.AgentTool: tool}})
	defer h.hostTools.Close()
	write := hostagent.WriteRequest{
		ID:   hostagent.WriteID{SourceEndpoint: "endpoint-source", Team: "panemux", RowID: "row-1"},
		Team: "panemux", From: "worker@local", To: "orch", Body: "payload",
	}

	_, err := pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	require.NoError(t, h.WriteHostAgent(context.Background(), "dev", "endpoint-a", write))
	require.Equal(t, write, <-writes)
	runs, unixDials := endpointA.counts()
	require.Equal(t, 1, runs)
	require.Equal(t, 1, unixDials)

	pool.Forget("dev")
	_, err = pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	err = h.WriteHostAgent(context.Background(), "dev", "endpoint-a", write)
	require.ErrorIs(t, err, hostexec.ErrEndpointMismatch)
	runs, unixDials = endpointB.counts()
	require.Zero(t, runs, "the replacement endpoint must not receive the agent startup probe")
	require.Zero(t, unixDials, "the replacement endpoint must not receive a streamlocal write channel")
}

func TestAgentDialAndObservationPorts(t *testing.T) {
	pool := hostexec.New(hostexec.Options{Hosts: func() []string { return []string{"remote"} },
		Dial: func(string) (hostexec.Conn, error) { return &stubTaskConn{}, nil }})
	defer pool.Close()
	h := &Handler{execution: pool}
	_, err := h.dialHostAgent(context.Background(), "absent", "/runtime/demo/agent.sock", "")
	require.Error(t, err)
	_, err = h.dialHostAgent(context.Background(), "remote", "/runtime/demo/agent.sock", "")
	require.ErrorContains(t, err, "unavailable")
	good := &acceptingAgentConn{}
	other := hostexec.New(hostexec.Options{Hosts: func() []string { return []string{"remote"} },
		Dial: func(string) (hostexec.Conn, error) { return good, nil }})
	defer other.Close()
	h.execution = other
	stream, err := h.dialHostAgent(context.Background(), "remote", "/runtime/demo/agent.sock", "")
	require.NoError(t, err)
	require.NoError(t, stream.Close())
	require.NoError(t, good.peer.Close())
	tool := hostagent.NewTool(agentInputFunc(func(context.Context, host.Host, string, io.Reader,
		...string) ([]byte, error) {
		return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
	}), hostagent.Source{})
	h.hostTools = hosttools.New(hosttools.Options{Hosts: func() []string { return []string{"remote"} },
		Tools: map[hosttools.ID]hosttools.Tool{hosttools.AgentTool: tool}})
	defer h.hostTools.Close()
	h.hostAgent = hostagent.NewClient(tool, func(context.Context, host.Host, string, string) (net.Conn, error) {
		local, peer := net.Pipe()
		go respondToAgent(peer)
		return local, nil
	})
	defer h.hostAgent.Close()
	result, _, err := h.observeHostAgent(context.Background(), "remote", false)
	require.NoError(t, err)
	require.Equal(t, app.HostOK, result.Status)
	_, _, err = h.observeHostAgent(context.Background(), "absent", false)
	require.Error(t, err)
}

func respondToAgent(conn net.Conn) {
	defer conn.Close()
	enc, dec := json.NewEncoder(conn), json.NewDecoder(conn)
	_ = enc.Encode(hostagent.Message{Op: "hello", Protocol: hostagent.Protocol})
	var req hostagent.Request
	if dec.Decode(&req) != nil {
		return
	}
	_ = enc.Encode(hostagent.Message{Op: "snapshot", Protocol: hostagent.Protocol,
		Host: app.HostResult{Status: app.HostOK}})
	for dec.Decode(&req) == nil {
		_ = enc.Encode(hostagent.Message{Op: "pong", Protocol: hostagent.Protocol, ID: req.ID})
	}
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

func TestWriteHostAgentUsesAgentToolAdmission(t *testing.T) {
	starts := 0
	tool := hostagent.NewTool(agentInputFunc(func(context.Context, host.Host, string, io.Reader,
		...string) ([]byte, error) {
		starts++
		return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
	}), hostagent.Source{})
	h := &Handler{}
	h.hostTools = hosttools.New(hosttools.Options{Hosts: func() []string { return []string{"remote"} },
		Tools: map[hosttools.ID]hosttools.Tool{hosttools.AgentTool: tool}})
	defer h.hostTools.Close()
	writes := make(chan hostagent.WriteRequest, 1)
	h.hostAgent = hostagent.NewClient(tool, func(context.Context, host.Host, string, string) (net.Conn, error) {
		local, peer := net.Pipe()
		go func() {
			defer peer.Close()
			enc, dec := json.NewEncoder(peer), json.NewDecoder(peer)
			_ = enc.Encode(hostagent.Message{Op: "hello", Protocol: hostagent.Protocol})
			var req hostagent.Request
			if dec.Decode(&req) == nil && req.Write != nil {
				writes <- *req.Write
				_ = enc.Encode(hostagent.Message{Op: "write_result", Protocol: hostagent.Protocol, ID: req.ID})
			}
		}()
		return local, nil
	})
	defer h.hostAgent.Close()
	write := hostagent.WriteRequest{
		ID:   hostagent.WriteID{SourceEndpoint: "endpoint-a", Team: "panemux", RowID: "row-1"},
		Team: "panemux", From: "worker@local", To: "orch", Body: "payload",
	}

	require.NoError(t, h.WriteHostAgent(context.Background(), "remote", "endpoint-a", write))
	require.Equal(t, 1, starts)
	select {
	case got := <-writes:
		require.Equal(t, write, got)
	default:
		t.Fatal("write did not reach the host agent")
	}
}

func TestWriteHostAgentFailureBranches(t *testing.T) {
	write := hostagent.WriteRequest{
		ID:   hostagent.WriteID{SourceEndpoint: "endpoint-a", Team: "panemux", RowID: "row-1"},
		Team: "panemux", From: "worker@local", To: "orch", Body: "payload",
	}

	t.Run("admission failure", func(t *testing.T) {
		h := &Handler{}
		h.hostTools = hosttools.New(hosttools.Options{Hosts: func() []string { return nil },
			Tools: map[hosttools.ID]hosttools.Tool{}})
		defer h.hostTools.Close()
		require.ErrorContains(t, h.WriteHostAgent(context.Background(), "remote", "endpoint-a", write),
			"admit host agent call")
	})

	t.Run("agent write failure", func(t *testing.T) {
		tool := hostagent.NewTool(agentInputFunc(func(context.Context, host.Host, string, io.Reader,
			...string) ([]byte, error) {
			return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
		}), hostagent.Source{})
		h := &Handler{}
		h.hostTools = hosttools.New(hosttools.Options{Hosts: func() []string { return []string{"remote"} },
			Tools: map[hosttools.ID]hosttools.Tool{hosttools.AgentTool: tool}})
		defer h.hostTools.Close()
		h.hostAgent = hostagent.NewClient(tool, func(context.Context, host.Host, string, string) (net.Conn, error) {
			return nil, io.ErrClosedPipe
		})
		defer h.hostAgent.Close()
		err := h.WriteHostAgent(context.Background(), "remote", "endpoint-a", write)
		require.ErrorIs(t, err, io.ErrClosedPipe)
		require.ErrorContains(t, err, "write host agent")
	})
}
