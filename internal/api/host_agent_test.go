package api

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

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
