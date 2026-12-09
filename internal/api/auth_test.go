package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/session"
)

func TestLoginCodes_SingleUseAndExpiry(t *testing.T) {
	now := time.Unix(1000, 0)
	c := newLoginCodes(func() time.Time { return now })

	code, err := c.issue()
	require.NoError(t, err)
	assert.Len(t, code, 32, "128 random bits, hex")
	assert.True(t, c.redeem(code))
	assert.False(t, c.redeem(code), "a code works once")
	assert.False(t, c.redeem("never-issued"))

	late, err := c.issue()
	require.NoError(t, err)
	now = now.Add(LoginCodeTTL)
	assert.False(t, c.redeem(late), "a code expires after LoginCodeTTL")

	justInTime, err := c.issue()
	require.NoError(t, err)
	now = now.Add(LoginCodeTTL - time.Nanosecond)
	assert.True(t, c.redeem(justInTime))
}

func TestLoginCodes_IssueForgetsExpiredCodes(t *testing.T) {
	now := time.Unix(1000, 0)
	c := newLoginCodes(func() time.Time { return now })
	_, err := c.issue()
	require.NoError(t, err)
	now = now.Add(LoginCodeTTL)
	_, err = c.issue()
	require.NoError(t, err)
	assert.Len(t, c.codes, 1, "the expired code is dropped when the next one is issued")
}

func TestAuthCodeThenExchange_ReturnsTokenOnce(t *testing.T) {
	cfg := defaultTestConfig()
	cfg.Server.AuthToken = "sekret"
	r := setupRouterWithHandler(NewHandler(cfg, session.NewManager(), nil, nil))

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/codes", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var issued loginCodeResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&issued))
	require.NotEmpty(t, issued.Code)

	exchange := func(body string) *httptest.ResponseRecorder {
		out := httptest.NewRecorder()
		r.ServeHTTP(out, httptest.NewRequest(http.MethodPost, AuthExchangePath, strings.NewReader(body)))
		return out
	}
	rec = exchange(`{"code":"` + issued.Code + `"}`)
	require.Equal(t, http.StatusOK, rec.Code)
	var got authExchangeResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&got))
	assert.Equal(t, "sekret", got.Token)

	assert.Equal(t, http.StatusUnauthorized, exchange(`{"code":"`+issued.Code+`"}`).Code, "replayed code")
	assert.Equal(t, http.StatusBadRequest, exchange(`{}`).Code)
	assert.Equal(t, http.StatusBadRequest, exchange(`not json`).Code)
}

func TestIssueLoginCode_IsRedeemable(t *testing.T) {
	h := NewHandler(defaultTestConfig(), session.NewManager(), nil, nil)
	code, err := h.IssueLoginCode()
	require.NoError(t, err)
	assert.True(t, h.login.redeem(code))
}
