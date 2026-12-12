package server

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"panemux/internal/api"
)

const bearerPrefix = "Bearer "

// authMiddleware requires the instance token on every /api and /ws path,
// registered or not, except api.AuthExchangePath. Static files, the SPA and
// /preview/* stay outside: previews authenticate by the token in their URL.
//
// REST clients send "Authorization: Bearer <token>". Browsers cannot set
// headers on a WebSocket upgrade, so an upgrade may instead offer the token
// as its only Sec-WebSocket-Protocol value; the WebSocket handlers echo it.
// See docs/security/auth.md.
func authMiddleware(token string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if requiresToken(r) && !requestHasToken(r, token) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func requiresToken(r *http.Request) bool {
	return apiOrWSPath(r.URL.Path) && r.URL.Path != api.AuthExchangePath
}

// apiOrWSPath reports whether p is /api, /ws or below either.
func apiOrWSPath(p string) bool {
	return p == "/api" || strings.HasPrefix(p, "/api/") || p == "/ws" || strings.HasPrefix(p, "/ws/")
}

func requestHasToken(r *http.Request, token string) bool {
	if validBearerToken(r.Header.Get("Authorization"), token) {
		return true
	}
	return r.Method == http.MethodGet && validToken(r.Header.Get("Sec-WebSocket-Protocol"), token)
}

// validBearerToken reports whether header is exactly "Bearer <token>".
func validBearerToken(header, token string) bool {
	return strings.HasPrefix(header, bearerPrefix) && validToken(strings.TrimPrefix(header, bearerPrefix), token)
}

// validToken compares in constant time; an empty token never validates, so
// an instance with no token rejects everything (fail closed).
func validToken(provided, token string) bool {
	return token != "" && subtle.ConstantTimeCompare([]byte(provided), []byte(token)) == 1
}
