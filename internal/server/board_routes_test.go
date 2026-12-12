package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/board"
	"panemux/internal/config"
	"panemux/internal/session"
)

func testConfigWithToken(token string) *config.Config {
	cfg := testConfig()
	cfg.Server.AuthToken = token
	return cfg
}

//efficacy:exempt Uses a loopback Host to preserve the existing bearer-auth contract.
func TestServer_BoardRoutes_WrongToken_Rejected(t *testing.T) {
	cfg := testConfigWithToken("secret-token")
	mgr := session.NewManager()
	cache := board.NewBoardCache()
	srv := New(cfg, mgr, cache, nil, nil, emptyFS)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://localhost/api/board/status", nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	srv.httpSrv.Handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

//efficacy:exempt Uses a loopback Host to preserve the existing bearer-auth contract.
func TestServer_BoardRoutes_CorrectToken_Reaches200(t *testing.T) {
	cfg := testConfigWithToken("secret-token")
	mgr := session.NewManager()
	cache := board.NewBoardCache()
	srv := New(cfg, mgr, cache, nil, nil, emptyFS)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://localhost/api/board/status", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	srv.httpSrv.Handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}

// A terminal WebSocket is reached only with the token, offered as the
// upgrade's subprotocol; 404 (unknown pane) shows the request got past auth.
func TestServer_WSRoute_RequiresToken(t *testing.T) {
	srv := New(testConfigWithToken("secret-token"), session.NewManager(), board.NewBoardCache(), nil, nil, emptyFS)

	rec := httptest.NewRecorder()
	srv.httpSrv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://localhost/ws/nonexistent-session", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://localhost/ws/nonexistent-session", nil)
	req.Header.Set("Sec-WebSocket-Protocol", "secret-token")
	srv.httpSrv.Handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)
}
