package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/config"
	"panemux/internal/session"
)

func testConfigWithToken(token string) *config.Config {
	cfg := testConfig()
	cfg.Server.AuthToken = token
	return cfg
}

// A terminal WebSocket is reached only with the token, offered as the
// upgrade's subprotocol; 404 (unknown pane) shows the request got past auth.
func TestServer_WSRoute_RequiresToken(t *testing.T) {
	srv := New(testConfigWithToken("secret-token"), session.NewManager(), emptyFS)

	rec := httptest.NewRecorder()
	srv.httpSrv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://localhost/ws/nonexistent-session", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://localhost/ws/nonexistent-session", nil)
	req.Header.Set("Sec-WebSocket-Protocol", "secret-token")
	srv.httpSrv.Handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)
}
