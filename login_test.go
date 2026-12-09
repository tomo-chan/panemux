package main

import (
	"bytes"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/config"
	"panemux/internal/homedir"
)

func TestLoginFragment(t *testing.T) {
	assert.Equal(t, "/#login=abc", loginFragment("abc"))
}

// loginServer stands in for a running panemux: it issues a code only to a
// request carrying the token.
func loginServer(t *testing.T, token string, status int, body string) (host string, port int) {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorized := r.Header.Get("Authorization") == "Bearer "+token
		if r.Method != http.MethodPost || r.URL.Path != "/api/auth/codes" || !authorized {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	u, err := url.Parse(ts.URL)
	require.NoError(t, err)
	h, p, err := net.SplitHostPort(u.Host)
	require.NoError(t, err)
	port, err = strconv.Atoi(p)
	require.NoError(t, err)
	return h, port
}

func loaderFor(host string, port int, token string) configLoader {
	cfg := &config.Config{Data: config.Data{Server: config.ServerConfig{Host: host, Port: port, AuthToken: token}}}
	return configLoader{
		load:          func(string) (*config.Config, error) { return cfg, nil },
		loadOrDefault: func() (*config.Config, error) { return cfg, nil },
	}
}

func TestRunLoginURL_PrintsURLAndFragment(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	host, port := loginServer(t, "tok", http.StatusOK, `{"code":"c0de"}`)
	var out, errOut bytes.Buffer

	code := runLoginURL(nil, loaderFor(host, port, "tok"), http.DefaultClient, &out, &errOut)

	require.Equal(t, 0, code, errOut.String())
	assert.Contains(t, out.String(), "http://"+net.JoinHostPort(host, strconv.Itoa(port))+"/#login=c0de\n")
	assert.Contains(t, out.String(), "proxy: /#login=c0de\n")
	assert.Contains(t, out.String(), "1m0s")
}

func TestRunLoginURL_Failures(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	t.Run("wrong token", func(t *testing.T) {
		host, port := loginServer(t, "tok", http.StatusOK, `{"code":"c0de"}`)
		var out, errOut bytes.Buffer
		assert.Equal(t, 1, runLoginURL(nil, loaderFor(host, port, "other"), http.DefaultClient, &out, &errOut))
		assert.Contains(t, errOut.String(), "401")
		assert.Empty(t, out.String())
	})
	t.Run("no code in body", func(t *testing.T) {
		host, port := loginServer(t, "tok", http.StatusOK, `{}`)
		var out, errOut bytes.Buffer
		assert.Equal(t, 1, runLoginURL(nil, loaderFor(host, port, "tok"), http.DefaultClient, &out, &errOut))
		assert.Contains(t, errOut.String(), "no login code")
	})
	t.Run("server not running", func(t *testing.T) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		port := l.Addr().(*net.TCPAddr).Port
		require.NoError(t, l.Close())
		var out, errOut bytes.Buffer
		assert.Equal(t, 1, runLoginURL(nil, loaderFor("127.0.0.1", port, "tok"), http.DefaultClient, &out, &errOut))
		assert.Contains(t, errOut.String(), "reaching panemux")
	})
	t.Run("config fails", func(t *testing.T) {
		loader := configLoader{
			load:          func(string) (*config.Config, error) { return nil, errors.New("boom") },
			loadOrDefault: func() (*config.Config, error) { return nil, errors.New("boom") },
		}
		var out, errOut bytes.Buffer
		assert.Equal(t, 1, runLoginURL(nil, loader, http.DefaultClient, &out, &errOut))
		assert.Contains(t, errOut.String(), "boom")
	})
	t.Run("bad flag", func(t *testing.T) {
		var out, errOut bytes.Buffer
		loader := loaderFor("127.0.0.1", 1, "tok")
		assert.Equal(t, 2, runLoginURL([]string{"--nope"}, loader, http.DefaultClient, &out, &errOut))
	})
}
