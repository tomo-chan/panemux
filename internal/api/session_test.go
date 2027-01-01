package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/config"
	"panemux/internal/session"
)

func TestGetSession_NeverReturnsTheToken(t *testing.T) {
	cfg := defaultTestConfig()
	cfg.Server.AuthToken = "sekret"
	h := newTestHandler(cfg, session.NewManager())
	r := setupRouterWithHandler(h)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	r.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "sekret", "the token is never in a response body")
}

// The dashboard offers the agmsg host tool only when relay.enabled is
// set, and this field is how it learns that.
func TestGetSession_RelayEnabled(t *testing.T) {
	tests := []struct {
		mutate func(cfg *config.Config)
		name   string
		want   bool
	}{
		{
			name:   "enabled reports true",
			mutate: func(cfg *config.Config) { cfg.Relay.Enabled = true },
			want:   true,
		},
		{
			name:   "explicitly disabled reports false",
			mutate: func(cfg *config.Config) { cfg.Relay.Enabled = false },
			want:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := defaultTestConfig()
			cfg.Server.AuthToken = "sekret"
			tt.mutate(cfg)
			h := newTestHandler(cfg, session.NewManager())
			r := setupRouterWithHandler(h)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/session", nil)
			r.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusOK, rec.Code)
			var resp sessionResponse
			require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
			assert.Equal(t, tt.want, resp.RelayEnabled)
		})
	}
}
