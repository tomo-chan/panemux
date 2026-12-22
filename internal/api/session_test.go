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

// The dashboard offers the agmsg host tool only when agent_board.enabled is
// set, and this field is how it learns that.
func TestGetSession_AgentBoardEnabled(t *testing.T) {
	tests := []struct {
		mutateLayout func(cfg *config.Config)
		name         string
		want         bool
	}{
		{
			name:         "one pane enabled reports true",
			mutateLayout: func(cfg *config.Config) { cfg.AgentBoard.Enabled = true },
			want:         true,
		},
		{
			name:         "pane explicitly disabled reports false",
			mutateLayout: func(cfg *config.Config) { cfg.AgentBoard.Enabled = false },
			want:         false,
		},
		{
			name:         "no panes reports false",
			mutateLayout: func(cfg *config.Config) { cfg.Layout.Children = nil },
			want:         false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := defaultTestConfig()
			cfg.Server.AuthToken = "sekret"
			tt.mutateLayout(cfg)
			h := newTestHandler(cfg, session.NewManager())
			r := setupRouterWithHandler(h)

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/session", nil)
			r.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusOK, rec.Code)
			var resp sessionResponse
			require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))
			assert.Equal(t, tt.want, resp.AgentBoardEnabled)
		})
	}
}
