package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/commandcenter"
	"panemux/internal/session"
)

func TestServer_LoopbackHost(t *testing.T) {
	binds := []struct {
		host       string
		restricted bool
	}{
		{"localhost", true}, {"LOCALHOST", true}, {"127.0.0.1", true},
		{"127.0.0.0", true}, {"127.255.255.255", true}, {"::1", true}, {"[::1]", true},
		{"0.0.0.0", false}, {"::", false}, {"192.0.2.1", false},
		{"2001:db8::1", false}, {"example.test", false},
	}
	hosts := []struct {
		host    string
		allowed bool
	}{
		{"localhost", true}, {"LOCALHOST:8080", true}, {"localhost:1", true},
		{"127.0.0.0", true}, {"127.255.255.255:65535", true}, {"127.0.0.1:3000", true},
		{"[::1]", true}, {"[::1]:8080", true}, {"[0:0:0:0:0:0:0:1]:443", true},
		{"", false}, {"example.test", false}, {"localhost.example.com", false},
		{"127.0.0.1.nip.io:8080", false}, {"::1", false}, {"::1:8080", false},
		{"0.0.0.0", false}, {"[::]", false}, {"192.0.2.1", false},
		{"[::ffff:127.0.0.1]", false}, {"localhost.", false}, {"127.1", false},
		{"127.00.0.1", false}, {"localhost:", false}, {"localhost:0", false},
		{"localhost:65536", false}, {"localhost:abc", false}, {"user@localhost", false},
		{"localhost/path", false}, {"[localhost]", false}, {"[127.0.0.1]", false},
		{"[::1%25lo0]", false}, {"[::1", false},
	}
	for _, bind := range binds {
		t.Run(bind.host, func(t *testing.T) {
			cfg := testConfig()
			cfg.Server.Host = bind.host
			srv := New(cfg, session.NewManager(), nil, nil, nil, fstest.MapFS{
				"frontend/dist/index.html": &fstest.MapFile{Data: []byte("dashboard")},
			})
			for _, host := range hosts {
				t.Run(host.host, func(t *testing.T) {
					req := httptest.NewRequest("GET", "/", nil)
					req.Host = host.host
					rec := httptest.NewRecorder()
					srv.httpSrv.Handler.ServeHTTP(rec, req)
					if bind.restricted && !host.allowed {
						assert.Equal(t, http.StatusForbidden, rec.Code)
						assert.Equal(t, "loopback Host required\n", rec.Body.String())
						assert.Equal(t, "text/plain; charset=utf-8", rec.Header().Get("Content-Type"))
					} else {
						assert.Equal(t, http.StatusOK, rec.Code)
						assert.Equal(t, "dashboard", rec.Body.String())
					}
				})
			}
		})
	}
}

func TestServer_EveryRouteRestrictsLoopbackHostBeforeHandler(t *testing.T) {
	runner := commandcenter.NewRunner(commandcenter.RunnerConfig{})
	srv := New(testConfigWithToken("secret-token"), session.NewManager(), nil, nil, runner, emptyFS)
	mux, ok := srv.httpSrv.Handler.(*chi.Mux)
	require.True(t, ok)
	checked := 0
	err := chi.Walk(mux, func(method, pattern string, _ http.Handler, mws ...func(http.Handler) http.Handler) error {
		checked++
		t.Run(method+" "+pattern, func(t *testing.T) {
			reached := false
			handler := chainMiddleware(mws, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
			req := httptest.NewRequest(method, routeRequestPath(pattern), nil)
			req.Host = "rebind.example.test:8080"
			req.Header.Set("Origin", "http://rebind.example.test:8080")
			req.Header.Set("Authorization", "Bearer secret-token")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusForbidden, rec.Code)
			assert.False(t, reached)
			assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
		})
		return nil
	})
	require.NoError(t, err)
	require.Positive(t, checked)
}

func TestServer_LoopbackHostBeforeCORSAndRouting(t *testing.T) {
	srv := New(testConfig(), session.NewManager(), nil, nil, nil, emptyFS)
	for _, method := range []string{"OPTIONS", "POST"} {
		for _, path := range []string{
			"/", "/api/not-registered", "/ws/not-registered",
			"/preview/not-registered/file.html", "/preview-assets/not-registered.js",
		} {
			t.Run(method+path, func(t *testing.T) {
				req := httptest.NewRequest(method, path, strings.NewReader("{}"))
				req.Host = "rebind.example.test"
				req.Header.Set("Origin", "http://rebind.example.test")
				rec := httptest.NewRecorder()
				srv.httpSrv.Handler.ServeHTTP(rec, req)
				assert.Equal(t, http.StatusForbidden, rec.Code)
				assert.Equal(t, "loopback Host required\n", rec.Body.String())
				assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
			})
		}
	}
}
