package api

import (
	"context"
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	"panemux/internal/host"
	"panemux/internal/hostexec"

	"github.com/stretchr/testify/require"
)

type stalledAgentConn struct{ stubTaskConn }

func (*stalledAgentConn) DialUnix(context.Context, string) (net.Conn, error) {
	return nil, context.DeadlineExceeded
}

func TestAgentDialTimeoutDiscardsTransportBeforeExecFallback(t *testing.T) {
	conn := &stalledAgentConn{}
	pool := hostexec.New(hostexec.Options{Hosts: func() []string { return []string{"remote"} },
		Dial: func(string) (hostexec.Conn, error) { return conn, nil }})
	defer pool.Close()
	_, err := pool.Connect(context.Background(), "remote")
	require.NoError(t, err)
	h := &Handler{execution: pool}
	_, err = h.dialHostAgent(context.Background(), host.Host("remote"), "/runtime/demo/agent.sock", "")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Nil(t, pool.Current("remote"))
}

func TestHostAgentRoutesRejectUnknownHostsAndActions(t *testing.T) {
	h, _ := codexHookHandler(t, "")
	router := setupRouterWithHandler(h)
	for _, test := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "/api/hosts/agent?host=absent", "", 404},
		{"POST", "/api/hosts/agent", `{"host":"absent","action":"stop"}`, 404},
		{"POST", "/api/hosts/agent", `{"host":"","action":"shell"}`, 422},
		{"POST", "/api/hosts/agent", `{"host":"","action":"stop","script":"bad"}`, 400},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(test.method, test.path, strings.NewReader(test.body)))
		require.Equal(t, test.status, w.Code)
	}
}
