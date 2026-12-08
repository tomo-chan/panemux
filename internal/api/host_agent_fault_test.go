package api

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/host"
	"panemux/internal/hostagent"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
	"panemux/internal/tasks"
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
	tool := hostagent.NewTool(agentInputFunc(func(context.Context, host.Host, string, io.Reader,
		...string) ([]byte, error) {
		return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
	}), hostagent.Source{})
	h.hostTools = hosttools.New(hosttools.Options{Hosts: func() []string { return []string{"remote"} },
		Tools: map[hosttools.ID]hosttools.Tool{hosttools.AgentTool: tool}})
	defer h.hostTools.Close()
	h.hostAgent = hostagent.NewClient(tool, func(context.Context, host.Host, string) (net.Conn, error) {
		local, peer := net.Pipe()
		go respondToAgent(peer)
		return local, nil
	})
	defer h.hostAgent.Close()
	result, _, err := h.observeHostAgent(context.Background(), "remote", false)
	require.NoError(t, err)
	require.Equal(t, tasks.HostOK, result.Status)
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
		Host: tasks.HostResult{Status: tasks.HostOK}})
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
