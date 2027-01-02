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

func diagServer(t *testing.T, token string, status int, body string) (host string, port int, requests *int) {
	t.Helper()
	calls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		authorized := r.Header.Get("Authorization") == "Bearer "+token
		if r.Method != http.MethodGet || r.URL.Path != "/api/diagnostics" || !authorized {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	u, err := url.Parse(ts.URL)
	require.NoError(t, err)
	host, rawPort, err := net.SplitHostPort(u.Host)
	require.NoError(t, err)
	port, err = strconv.Atoi(rawPort)
	require.NoError(t, err)
	return host, port, &calls
}

type diagRoundTripFunc func(*http.Request) (*http.Response, error)

func (f diagRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type diagFailingBody struct{}

func (diagFailingBody) Read([]byte) (int, error) { return 0, errors.New("read failed") }
func (diagFailingBody) Close() error             { return nil }

const diagFixtureBody = `{
  "started_at": "2027-01-02T03:04:05Z",
  "hosts": [
    {
      "name": "local",
      "traffic": {
        "terminal_output": {
          "bytes": 128,
          "writes": 1,
          "blocked": {"count": 1, "sum_ms": 150, "max_ms": 150, "last_ms": 150},
          "stalled_ms_total": 150
        }
      },
      "collection": {"count": 1, "sum_ms": 40, "max_ms": 40, "last_ms": 40},
      "propagation": {"count": 1, "sum_ms": 4, "max_ms": 4, "last_ms": 4}
    }
  ],
  "task_conflicts": {"launch": 1, "resume": 0, "attach": 0, "cli_missing": 1},
  "relay": {"destinations": [{"host": "builder", "pending": 2, "oldest_pending_age_ms": 1500}]}
}`

func TestRunDiagJSONPrintsTheRawResponse(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	host, port, calls := diagServer(t, "tok", http.StatusOK, diagFixtureBody)
	var out, errOut bytes.Buffer

	code := runDiag([]string{"--json"}, loaderFor(host, port, "tok"), http.DefaultClient, &out, &errOut)

	require.Equal(t, 0, code, errOut.String())
	assert.Equal(t, diagFixtureBody+"\n", out.String())
	assert.Equal(t, 1, *calls)
	assert.Empty(t, errOut.String())
}

func TestRunDiagHumanReadableSummarizesWithoutContent(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	host, port, _ := diagServer(t, "tok", http.StatusOK, diagFixtureBody)
	var out, errOut bytes.Buffer

	code := runDiag(nil, loaderFor(host, port, "tok"), http.DefaultClient, &out, &errOut)

	require.Equal(t, 0, code, errOut.String())
	text := out.String()
	assert.Contains(t, text, "started_at: 2027-01-02T03:04:05Z")
	assert.Contains(t, text, "host local")
	assert.Contains(t, text,
		"traffic terminal_output: bytes=128 writes=1 blocked_count=1 blocked_sum_ms=150 "+
			"blocked_max_ms=150 blocked_last_ms=150 stalled_ms_total=150")
	assert.Contains(t, text, "collection: count=1 sum_ms=40 max_ms=40 last_ms=40")
	assert.Contains(t, text, "propagation: count=1 sum_ms=4 max_ms=4 last_ms=4")
	assert.Contains(t, text, "task_conflicts: launch=1 resume=0 attach=0 cli_missing=1")
	assert.Contains(t, text, "relay builder: pending=2 oldest_pending_age_ms=1500")
}

func TestRunDiagHumanReadableReportsEmptySections(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	body := `{
	  "started_at": "2027-01-02T03:04:05Z",
	  "hosts": [],
	  "task_conflicts": {"launch": 0, "resume": 0, "attach": 0, "cli_missing": 0},
	  "relay": {"destinations": []}
	}`
	host, port, _ := diagServer(t, "tok", http.StatusOK, body)
	var out, errOut bytes.Buffer

	code := runDiag(nil, loaderFor(host, port, "tok"), http.DefaultClient, &out, &errOut)

	require.Equal(t, 0, code, errOut.String())
	assert.Contains(t, out.String(), "hosts: none")
	assert.Contains(t, out.String(), "relay: none")
}

func TestRunDiagFailures(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	t.Run("load config", func(t *testing.T) {
		broken := errors.New("config broken")
		loader := configLoader{loadOrDefault: func() (*config.Config, error) { return nil, broken }}
		var out, errOut bytes.Buffer
		assert.Equal(t, 1, runDiag(nil, loader, http.DefaultClient, &out, &errOut))
		assert.Contains(t, errOut.String(), "config broken")
		assert.Empty(t, out.String())
	})
	t.Run("server not running", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		port := listener.Addr().(*net.TCPAddr).Port
		require.NoError(t, listener.Close())
		var out, errOut bytes.Buffer
		assert.Equal(t, 1, runDiag(nil, loaderFor("127.0.0.1", port, "tok"), http.DefaultClient, &out, &errOut))
		assert.Contains(t, errOut.String(), "panemux diag: reaching panemux")
		assert.NotContains(t, errOut.String(), "\n\n")
		assert.Empty(t, out.String())
	})
	t.Run("bad status", func(t *testing.T) {
		host, port, _ := diagServer(t, "tok", http.StatusInternalServerError, `{}`)
		var out, errOut bytes.Buffer
		assert.Equal(t, 1, runDiag(nil, loaderFor(host, port, "tok"), http.DefaultClient, &out, &errOut))
		assert.Contains(t, errOut.String(), "panemux diag:")
	})
	t.Run("invalid diagnostics JSON", func(t *testing.T) {
		host, port, _ := diagServer(t, "tok", http.StatusOK, `not-json`)
		var out, errOut bytes.Buffer
		assert.Equal(t, 1, runDiag(nil, loaderFor(host, port, "tok"), http.DefaultClient, &out, &errOut))
		assert.Contains(t, errOut.String(), "invalid diagnostics JSON")
		assert.Empty(t, out.String())
	})
	t.Run("bad flag", func(t *testing.T) {
		var out, errOut bytes.Buffer
		assert.Equal(t, 2, runDiag([]string{"--nope"}, loaderFor("127.0.0.1", 1, "tok"), http.DefaultClient, &out, &errOut))
	})
}

func TestFetchDiagnosticsReportsAResponseReadFailure(t *testing.T) {
	client := &http.Client{Transport: diagRoundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Body:       diagFailingBody{},
			Header:     make(http.Header),
		}, nil
	})}

	_, err := fetchDiagnostics(client, "http://panemux.test", "tok")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "reading diagnostics")
}
