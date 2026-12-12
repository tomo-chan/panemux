package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// LoginCodeTTL is how long a one-time login code can be exchanged for the
// token. The code travels in a URL fragment the person opens right away.
const LoginCodeTTL = 60 * time.Second

// AuthExchangePath is the one API route reachable without the token: it
// trades a one-time login code for the token. internal/server exempts
// exactly this path from authentication.
const AuthExchangePath = "/api/auth/exchange"

// loginCodes holds the one-time codes that hand the instance token to a
// browser. Each code is single-use and expires after LoginCodeTTL. See
// docs/security/auth.md.
type loginCodes struct {
	codes map[string]time.Time // code -> expiry
	now   func() time.Time
	mu    sync.Mutex
}

func newLoginCodes(now func() time.Time) *loginCodes {
	return &loginCodes{codes: map[string]time.Time{}, now: now}
}

// issue returns a new random code and forgets every expired one.
func (c *loginCodes) issue() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil { //coverage:exempt crypto/rand does not fail on supported platforms
		return "", fmt.Errorf("generating login code: %w", err)
	}
	code := hex.EncodeToString(buf)
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for k, exp := range c.codes {
		if !now.Before(exp) {
			delete(c.codes, k)
		}
	}
	c.codes[code] = now.Add(LoginCodeTTL)
	return code, nil
}

// redeem reports whether code was issued and has not expired, and consumes it.
func (c *loginCodes) redeem(code string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	exp, ok := c.codes[code]
	if !ok {
		return false
	}
	delete(c.codes, code)
	return c.now().Before(exp)
}

// IssueLoginCode returns a one-time code for the login URL that
// `panemux --open` opens.
func (h *Handler) IssueLoginCode() (string, error) {
	return h.login.issue()
}

type loginCodeResponse struct {
	Code string `json:"code"`
}

// PostAuthCode issues a one-time login code. It sits behind token
// authentication: `panemux login-url` calls it with the token it read from
// the token file or config.
func (h *Handler) PostAuthCode(w http.ResponseWriter, _ *http.Request) {
	code, err := h.login.issue()
	if err != nil { //coverage:exempt issue fails only when crypto/rand does
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, loginCodeResponse{Code: code})
}

type authExchangeRequest struct {
	Code string `json:"code"`
}

type authExchangeResponse struct {
	Token string `json:"token"`
}

// PostAuthExchange trades a one-time login code for the token. It is the
// only API route that does not require the token itself.
func (h *Handler) PostAuthExchange(w http.ResponseWriter, r *http.Request) {
	var req authExchangeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req); err != nil || req.Code == "" {
		writeJSONError(w, http.StatusBadRequest, "code is required")
		return
	}
	if !h.login.redeem(req.Code) {
		writeJSONError(w, http.StatusUnauthorized, "invalid or expired login code")
		return
	}
	writeJSON(w, authExchangeResponse{Token: h.cfg.Server.AuthToken})
}

type sessionResponse struct {
	CommandCenterEnabled bool `json:"command_center_enabled"`
	AgentBoardEnabled    bool `json:"agent_board_enabled"`
}

// GetSession tells an authenticated dashboard which optional features this
// instance runs.
func (h *Handler) GetSession(w http.ResponseWriter, _ *http.Request) {
	h.cfgMu.RLock()
	agentBoardEnabled := h.cfg.AgentBoard.Enabled
	h.cfgMu.RUnlock()
	writeJSON(w, sessionResponse{
		CommandCenterEnabled: h.commandCenterAvailable,
		AgentBoardEnabled:    agentBoardEnabled,
	})
}
