package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func okHandler() (http.Handler, *bool) {
	called := false
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	return h, &called
}

// Every /api and /ws path needs the token, registered or not; the exchange
// route, static files, the SPA and previews do not. A WebSocket upgrade (a
// GET) may carry the token as its subprotocol because a browser cannot set
// Authorization on one.
func TestAuthMiddleware_Matrix(t *testing.T) {
	const token = "secret-token"
	tests := []struct {
		name, method, path, authorization, protocol string
		want                                        int
	}{
		{"api without token", http.MethodGet, "/api/layout", "", "", http.StatusUnauthorized},
		{"api wrong token", http.MethodGet, "/api/layout", "Bearer wrong", "", http.StatusUnauthorized},
		{"api no Bearer prefix", http.MethodGet, "/api/layout", token, "", http.StatusUnauthorized},
		{"api with token", http.MethodGet, "/api/layout", "Bearer " + token, "", http.StatusOK},
		{"diagnostics needs token", http.MethodGet, "/api/diagnostics", "", "", http.StatusUnauthorized},
		{"api root", http.MethodGet, "/api", "", "", http.StatusUnauthorized},
		{"unregistered api path", http.MethodGet, "/api/nope", "", "", http.StatusUnauthorized},
		{"former board route", http.MethodGet, "/api/board/status", "", "", http.StatusUnauthorized},
		{"former bootstrap route", http.MethodGet, "/api/session-token", "", "", http.StatusUnauthorized},
		{"host agent route", http.MethodPost, "/api/hosts/agent", "", "", http.StatusUnauthorized},
		{"exchange is open", http.MethodPost, "/api/auth/exchange", "", "", http.StatusOK},
		{"exchange subpath is not", http.MethodPost, "/api/auth/exchange/x", "", "", http.StatusUnauthorized},
		{"code issuing needs token", http.MethodPost, "/api/auth/codes", "", "", http.StatusUnauthorized},
		{"terminal ws without token", http.MethodGet, "/ws/pane-1", "", "", http.StatusUnauthorized},
		{"terminal ws protocol token", http.MethodGet, "/ws/pane-1", "", token, http.StatusOK},
		{"terminal ws wrong protocol", http.MethodGet, "/ws/pane-1", "", "wrong", http.StatusUnauthorized},
		{"events ws protocol token", http.MethodGet, "/ws/events", "", token, http.StatusOK},
		{"legacy events ws protocol token", http.MethodGet, "/ws/tasks/events", "", token, http.StatusOK},
		{"ws root", http.MethodGet, "/ws", "", "", http.StatusUnauthorized},
		{"protocol token is not for POST", http.MethodPost, "/api/layout", "", token, http.StatusUnauthorized},
		{"spa is open", http.MethodGet, "/", "", "", http.StatusOK},
		{"assets are open", http.MethodGet, "/assets/app.js", "", "", http.StatusOK},
		{"preview is open", http.MethodGet, "/preview/tok/index.html", "", "", http.StatusOK},
		{"lookalike prefix is open", http.MethodGet, "/apix", "", "", http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inner, called := okHandler()
			req := httptest.NewRequest(tt.method, tt.path, nil)
			if tt.authorization != "" {
				req.Header.Set("Authorization", tt.authorization)
			}
			if tt.protocol != "" {
				req.Header.Set("Sec-WebSocket-Protocol", tt.protocol)
			}
			rr := httptest.NewRecorder()
			authMiddleware(token)(inner).ServeHTTP(rr, req)
			assert.Equal(t, tt.want, rr.Code)
			assert.Equal(t, tt.want == http.StatusOK, *called, "the wrapped handler runs only when allowed")
		})
	}
}

func TestAuthMiddleware_EmptyTokenFailsClosed(t *testing.T) {
	inner, called := okHandler()
	req := httptest.NewRequest(http.MethodGet, "/api/layout", nil)
	req.Header.Set("Authorization", "Bearer ")
	rr := httptest.NewRecorder()
	authMiddleware("")(inner).ServeHTTP(rr, req)
	assert.Equal(t, http.StatusUnauthorized, rr.Code)
	assert.False(t, *called)
}

func TestValidBearerToken_TableDriven(t *testing.T) {
	tests := []struct {
		name   string
		header string
		token  string
		want   bool
	}{
		{"exact match", "Bearer abc123", "abc123", true},
		{"wrong token", "Bearer wrong", "abc123", false},
		{"no prefix", "abc123", "abc123", false},
		{"empty header", "", "abc123", false},
		{"empty configured token", "Bearer ", "", false},
		{"case-sensitive prefix", "bearer abc123", "abc123", false},
		{"trailing whitespace differs", "Bearer abc123 ", "abc123", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, validBearerToken(tt.header, tt.token))
		})
	}
}
