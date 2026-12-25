package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/config"
	"panemux/internal/fileops"
	"panemux/internal/homedir"
	"panemux/internal/hostexec"
	"panemux/internal/session"
)

const sshConnectionsPath = "/api/config/ssh-connections"

// sshConnectionsTestYAML has one entry a pane uses, one with a password and
// one that is only a name, so each of the entry's derived fields has a case.
const sshConnectionsTestYAML = `
server:
  port: 8080
  host: "127.0.0.1"
ssh_connections:
  used:
    host: used.invalid
    user: demo
  secret:
    host: secret.invalid
    user: demo
    port: 2222
    key_file: /remote/home/demo/.ssh/id_ed25519
    known_hosts_file: /remote/home/demo/.ssh/known_hosts
    password: hunter2-original
  from-ssh-config: {}
workspaces:
  active: one
  items:
    - id: one
      title: One
      layout:
        direction: horizontal
        children:
          - size: 100
            pane:
              id: one-ssh
              type: ssh
              connection: used
`

// sshConnectionsEnv is a handler over a config loaded from a real file, so a
// test can read back what a route persisted, plus the ~/.ssh/config it sees.
type sshConnectionsEnv struct {
	h       *Handler
	cfg     *config.Config
	path    string
	sshPath string
}

func newSSHConnectionsEnv(t *testing.T, sshConfig string) *sshConnectionsEnv {
	t.Helper()
	return newSSHConnectionsEnvWithYAML(t, sshConfig, sshConnectionsTestYAML, nil)
}

func newSSHConnectionsEnvWithYAML(
	t *testing.T, sshConfig, configYAML string, beforeLoad func(*testing.T),
) *sshConnectionsEnv {
	t.Helper()
	home := t.TempDir()
	homedir.SetForTest(t, home)
	sshPath := filepath.Join(home, ".ssh", "config")
	require.NoError(t, os.MkdirAll(filepath.Dir(sshPath), 0o700))
	require.NoError(t, os.WriteFile(sshPath, []byte(sshConfig), 0o600))

	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(configYAML), 0o600))
	if beforeLoad != nil {
		beforeLoad(t)
	}
	cfg, err := config.Load(path)
	require.NoError(t, err)

	h := newTestHandler(cfg, session.NewManager())
	h.SetTaskService(composedTaskServiceWithExecution(taskServiceOptions(h), h.execution, nil))
	h.sshConfigPath = sshPath
	return &sshConnectionsEnv{h: h, cfg: cfg, path: path, sshPath: sshPath}
}

const fromSSHConfigBlock = "Host from-ssh-config\n  HostName from.invalid\n  User demo\n"

func (e *sshConnectionsEnv) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	setupRouterWithHandler(e.h).ServeHTTP(rec, req)
	return rec
}

func (e *sshConnectionsEnv) reload(t *testing.T) map[string]config.SSHConnection {
	t.Helper()
	cfg, err := config.Load(e.path)
	require.NoError(t, err)
	return cfg.SSHConnections
}

func decodeSSHConnectionEntry(t *testing.T, rec *httptest.ResponseRecorder) sshConnectionEntry {
	t.Helper()
	var entry sshConnectionEntry
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &entry), rec.Body.String())
	return entry
}

func sshConnectionsTestYAMLWithSecretFiles(keyFile, knownHostsFile string) string {
	const keyLine = "    key_file: /remote/home/demo/.ssh/id_ed25519\n"
	configYAML := sshConnectionsTestYAML
	if keyFile == "" {
		configYAML = strings.Replace(configYAML, keyLine, "", 1)
	} else {
		configYAML = strings.Replace(configYAML, keyLine, "    key_file: "+keyFile+"\n", 1)
	}
	return strings.Replace(configYAML,
		"    known_hosts_file: /remote/home/demo/.ssh/known_hosts",
		"    known_hosts_file: "+knownHostsFile, 1)
}

func findTaskHostResponse(t *testing.T, resp tasksResponse, name string) taskHostResponse {
	t.Helper()
	for _, host := range resp.Hosts {
		if host.Name == name {
			return host
		}
	}
	require.Failf(t, "host not found", "%q in %+v", name, resp.Hosts)
	return taskHostResponse{}
}

func TestGetConfigSSHConnections_ListsEveryEntryWithoutItsPassword(t *testing.T) {
	e := newSSHConnectionsEnv(t, fromSSHConfigBlock)

	rec := e.do(t, http.MethodGet, sshConnectionsPath, "")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "hunter2-original")
	assert.NotContains(t, rec.Body.String(), `"password"`)
	var resp sshConnectionsListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, []sshConnectionEntry{
		{Name: "from-ssh-config", InSSHConfig: true, Panes: []string{}},
		{
			Name: "secret", Host: "secret.invalid", User: "demo", Port: 2222,
			KeyFile:        "/remote/home/demo/.ssh/id_ed25519",
			KnownHostsFile: "/remote/home/demo/.ssh/known_hosts",
			HasPassword:    true, Panes: []string{},
		},
		{Name: "used", Host: "used.invalid", User: "demo", Panes: []string{"one-ssh"}},
	}, resp.Connections)
}

func TestGetConfigSSHConnections_NoEntriesIsAnEmptyList(t *testing.T) {
	cfg := defaultTestConfig()
	rec := httptest.NewRecorder()
	setupRouter(cfg, session.NewManager()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, sshConnectionsPath, nil))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"connections":[]}`, rec.Body.String())
}

func TestPostConfigSSHConnection_CreatesPersistsAndBecomesADashboardHost(t *testing.T) {
	e := newSSHConnectionsEnv(t, fromSSHConfigBlock)
	useTaskService(e.h, taskCollection("l", ""), map[string]hostexec.Conn{})

	rec := e.do(t, http.MethodPost, sshConnectionsPath,
		`{"name":"gpu","host":"gpu.invalid","user":"demo","port":2200,"key_file":"~/.ssh/id","password":"new-secret"}`)

	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "new-secret")
	entry := decodeSSHConnectionEntry(t, rec)
	home, err := homedir.Dir()
	require.NoError(t, err)
	wantKey := filepath.Join(home, ".ssh", "id")
	assert.Equal(t, sshConnectionEntry{
		Name: "gpu", Host: "gpu.invalid", User: "demo", Port: 2200, KeyFile: wantKey,
		HasPassword: true, Panes: []string{},
	}, entry)

	want := config.SSHConnection{Host: "gpu.invalid", User: "demo", Port: 2200, KeyFile: wantKey, Password: "new-secret"}
	assert.Equal(t, want, e.cfg.SSHConnections["gpu"])
	assert.Equal(t, want, e.reload(t)["gpu"])

	var hosts []string
	for _, host := range getTasks(t, e.h).Hosts {
		hosts = append(hosts, host.Name)
	}
	assert.Contains(t, hosts, "gpu")
}

func TestPostConfigSSHConnection_NameOnlyEntryForASSHConfigHost(t *testing.T) {
	e := newSSHConnectionsEnv(t, fromSSHConfigBlock+"Host bastion\n  HostName bastion.invalid\n")

	rec := e.do(t, http.MethodPost, sshConnectionsPath, `{"name":"bastion"}`)

	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, sshConnectionEntry{Name: "bastion", InSSHConfig: true, Panes: []string{}},
		decodeSSHConnectionEntry(t, rec))
	assert.Equal(t, config.SSHConnection{}, e.reload(t)["bastion"])
}

// postSSHConnectionRejections is every POST body the route refuses, with why.
var postSSHConnectionRejections = []struct {
	name       string
	body       string
	wantError  string
	wantStatus int
}{
	{name: "malformed JSON", body: `{`, wantStatus: http.StatusBadRequest, wantError: "invalid request body"},
	{
		name:       "unknown field",
		body:       `{"name":"x","hostname":"x"}`,
		wantStatus: http.StatusBadRequest,
		wantError:  "invalid request body",
	},
	{
		name:       "no name",
		body:       `{"host":"x.invalid"}`,
		wantStatus: http.StatusUnprocessableEntity,
		wantError:  "name is required",
	},
	{
		name:       "bad name",
		body:       `{"name":"a b","host":"x.invalid"}`,
		wantStatus: http.StatusUnprocessableEntity,
		wantError:  "name must contain only",
	},
	{
		name:       "bad port",
		body:       `{"name":"x","host":"x.invalid","port":70000}`,
		wantStatus: http.StatusUnprocessableEntity,
		wantError:  "port must be between",
	},
	{
		name:       "relative key file",
		body:       `{"name":"x","host":"x.invalid","key_file":"id"}`,
		wantStatus: http.StatusUnprocessableEntity,
		wantError:  "key_file must be",
	},
	{
		name:       "control character",
		body:       `{"name":"x","host":"x\ninvalid"}`,
		wantStatus: http.StatusUnprocessableEntity,
		wantError:  "host must not contain",
	},
	{
		name: "no host and no ssh config block", body: `{"name":"nowhere"}`,
		wantStatus: http.StatusUnprocessableEntity, wantError: `~/.ssh/config has no Host block named "nowhere"`,
	},
	{
		name:       "clear_password on create",
		body:       `{"name":"x","host":"x.invalid","clear_password":true}`,
		wantStatus: http.StatusUnprocessableEntity,
		wantError:  "clear_password",
	},
	{
		name:       "duplicate name",
		body:       `{"name":"used","host":"x.invalid"}`,
		wantStatus: http.StatusConflict,
		wantError:  `ssh connection "used" already exists`,
	},
}

func TestPostConfigSSHConnection_Rejections(t *testing.T) {
	for _, tt := range postSSHConnectionRejections {
		t.Run(tt.name, func(t *testing.T) {
			e := newSSHConnectionsEnv(t, fromSSHConfigBlock)
			before := e.reload(t)

			rec := e.do(t, http.MethodPost, sshConnectionsPath, tt.body)

			assert.Equal(t, tt.wantStatus, rec.Code)
			assert.Contains(t, responseError(t, rec), tt.wantError)
			assert.Equal(t, before, e.cfg.SSHConnections)
			assert.Equal(t, before, e.reload(t))
		})
	}
}

func TestConfigSSHConnectionRoutes_RefuseCrossSiteRequests(t *testing.T) {
	for _, route := range []struct{ method, path, body string }{
		{http.MethodGet, sshConnectionsPath, ""},
		{http.MethodPost, sshConnectionsPath, `{"name":"x","host":"x.invalid"}`},
		{http.MethodPut, sshConnectionsPath + "/used", `{"host":"x.invalid"}`},
		{http.MethodDelete, sshConnectionsPath + "/secret", ""},
	} {
		t.Run(route.method, func(t *testing.T) {
			e := newSSHConnectionsEnv(t, fromSSHConfigBlock)
			before := e.reload(t)
			req := httptest.NewRequest(route.method, route.path, bytes.NewBufferString(route.body))
			req.Header.Set("Sec-Fetch-Site", "cross-site")
			rec := httptest.NewRecorder()

			setupRouterWithHandler(e.h).ServeHTTP(rec, req)

			assert.Equal(t, http.StatusForbidden, rec.Code)
			assert.Equal(t, before, e.reload(t))
		})
	}
}

func TestPutConfigSSHConnection_PasswordContract(t *testing.T) {
	tests := []struct {
		name         string
		body         string
		wantPassword string
	}{
		{name: "left out keeps it", body: `{"host":"moved.invalid","user":"demo"}`, wantPassword: "hunter2-original"},
		{
			name:         "empty keeps it",
			body:         `{"host":"moved.invalid","user":"demo","password":""}`,
			wantPassword: "hunter2-original",
		},
		{
			name:         "a value replaces it",
			body:         `{"host":"moved.invalid","user":"demo","password":"replaced"}`,
			wantPassword: "replaced",
		},
		{
			name:         "clear_password removes it",
			body:         `{"host":"moved.invalid","user":"demo","clear_password":true}`,
			wantPassword: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newSSHConnectionsEnv(t, fromSSHConfigBlock)

			rec := e.do(t, http.MethodPut, sshConnectionsPath+"/secret", tt.body)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), "hunter2-original")
			assert.NotContains(t, rec.Body.String(), "replaced")
			entry := decodeSSHConnectionEntry(t, rec)
			assert.Equal(t, tt.wantPassword != "", entry.HasPassword)
			// The fields the body sets replace the entry's: port, key_file
			// and known_hosts_file were left out, so they are cleared.
			want := config.SSHConnection{Host: "moved.invalid", User: "demo", Password: tt.wantPassword}
			assert.Equal(t, want, e.cfg.SSHConnections["secret"])
			assert.Equal(t, want, e.reload(t)["secret"])
		})
	}
}

func TestPutConfigSSHConnection_Rejections(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		body       string
		wantError  string
		wantStatus int
	}{
		{
			name:       "unknown entry",
			path:       "/missing",
			body:       `{"host":"x.invalid"}`,
			wantStatus: http.StatusNotFound,
			wantError:  `ssh connection "missing" not found`,
		},
		{
			name:       "malformed JSON",
			path:       "/secret",
			body:       `{`,
			wantStatus: http.StatusBadRequest,
			wantError:  "invalid request body",
		},
		{
			name:       "renaming",
			path:       "/secret",
			body:       `{"name":"other","host":"x.invalid"}`,
			wantStatus: http.StatusUnprocessableEntity,
			wantError:  "cannot be renamed",
		},
		{
			name:       "bad port",
			path:       "/secret",
			body:       `{"host":"x.invalid","port":-1}`,
			wantStatus: http.StatusUnprocessableEntity,
			wantError:  "port must be between",
		},
		{
			name: "password and clear_password", path: "/secret",
			body:       `{"host":"x.invalid","password":"p","clear_password":true}`,
			wantStatus: http.StatusUnprocessableEntity, wantError: "clear_password",
		},
		{
			name: "clearing the host with no ssh config block", path: "/used", body: `{"user":"demo"}`,
			wantStatus: http.StatusUnprocessableEntity, wantError: `~/.ssh/config has no Host block named "used"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newSSHConnectionsEnv(t, fromSSHConfigBlock)
			before := e.reload(t)

			rec := e.do(t, http.MethodPut, sshConnectionsPath+tt.path, tt.body)

			assert.Equal(t, tt.wantStatus, rec.Code)
			assert.Contains(t, responseError(t, rec), tt.wantError)
			assert.NotContains(t, rec.Body.String(), "hunter2-original")
			assert.Equal(t, before, e.cfg.SSHConnections)
			assert.Equal(t, before, e.reload(t))
		})
	}
}

func TestPutConfigSSHConnection_SameNameInBodyIsAccepted(t *testing.T) {
	e := newSSHConnectionsEnv(t, fromSSHConfigBlock)

	rec := e.do(t, http.MethodPut, sshConnectionsPath+"/used", `{"name":"used","host":"used2.invalid"}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "used2.invalid", e.reload(t)["used"].Host)
}

// An edited entry is dialed again with its new details on the next
// collection, rather than the dashboard going on using the connection it
// opened with the old ones.
//
//efficacy:exempt pins pre-existing replacement behavior; the tilde table beside it is this branch's red test
func TestPutConfigSSHConnection_DropsTheDashboardConnection(t *testing.T) {
	e := newSSHConnectionsEnv(t, fromSSHConfigBlock)
	conn := &closeCountingConn{stubTaskConn: stubTaskConn{output: taskCollection("s", "")}}
	useTaskService(e.h, taskCollection("l", ""), map[string]hostexec.Conn{"used": conn})
	e.h.taskGitLookup = noTaskGit
	getTasks(t, e.h)
	require.Equal(t, 0, conn.closed)

	rec := e.do(t, http.MethodPut, sshConnectionsPath+"/used", `{"host":"used2.invalid"}`)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, 1, conn.closed)
}

type homeRecoveryTildeReplacementCase struct {
	name              string
	storedKey         string
	requestKey        string
	storedKnownHost   string
	requestKnownHost  string
	unexpandedFailure string
}

var homeRecoveryTildeReplacementTests = []homeRecoveryTildeReplacementCase{
	{
		name:              "key file",
		storedKey:         "~/.ssh/id_ed25519",
		requestKey:        "/remote/home/demo/.ssh/id_ed25519",
		storedKnownHost:   "/remote/home/demo/.ssh/known_hosts",
		requestKnownHost:  "/remote/home/demo/.ssh/known_hosts",
		unexpandedFailure: "key file ~/.ssh/id_ed25519 is not an absolute path",
	},
	{
		name:              "known hosts file",
		storedKnownHost:   "~/.ssh/known_hosts",
		requestKnownHost:  "/remote/home/demo/.ssh/known_hosts",
		unexpandedFailure: "known_hosts file ~/.ssh/known_hosts is not an absolute path",
	},
}

func useCountingProductionTaskDialer(h *Handler, hostName string) *atomic.Int32 {
	dials := &atomic.Int32{}
	h.SetTaskService(composedTaskService(taskServiceOptions(h), func(name string) (hostexec.Conn, error) {
		if name == hostName {
			dials.Add(1)
		}
		return h.dialTaskHost(name)
	}, func(context.Context, string) ([]byte, error) { return taskCollection("l", ""), nil }, nil))
	return dials
}

func TestPutConfigSSHConnection_UnexpandedTildeFromFailedHomeLookupIsAReplacement(t *testing.T) {
	for _, tt := range homeRecoveryTildeReplacementTests {
		t.Run(tt.name, func(t *testing.T) {
			e := newSSHConnectionsEnvWithYAML(t, fromSSHConfigBlock,
				sshConnectionsTestYAMLWithSecretFiles(tt.storedKey, tt.storedKnownHost),
				func(t *testing.T) { homedir.SetFailingForTest(t, errors.New("no home directory")) })
			stored := e.cfg.SSHConnections["secret"]
			require.Equal(t, tt.storedKey, stored.KeyFile)
			require.Equal(t, tt.storedKnownHost, stored.KnownHostsFile)
			dials := useCountingProductionTaskDialer(e.h, "secret")
			e.h.taskGitLookup = noTaskGit

			broken := findTaskHostResponse(t, getTasks(t, e.h), "secret")
			require.Contains(t, broken.Error, tt.unexpandedFailure)
			require.Equal(t, int32(1), dials.Load())
			getTasks(t, e.h)
			require.Equal(t, int32(1), dials.Load(), "the dial failure is remembered")
			homedir.SetForTest(t, "/remote/home/demo")
			body, err := json.Marshal(map[string]any{
				"host":             "secret.invalid",
				"user":             "demo",
				"port":             2222,
				"key_file":         tt.requestKey,
				"known_hosts_file": tt.requestKnownHost,
			})
			require.NoError(t, err)

			rec := e.do(t, http.MethodPut, sshConnectionsPath+"/secret", string(body))

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			repaired := findTaskHostResponse(t, getTasks(t, e.h), "secret")
			assert.Equal(t, int32(2), dials.Load(), "the edit must discard the remembered failure")
			assert.NotContains(t, repaired.Error, tt.unexpandedFailure)
		})
	}
}

type tildeSSHConnectionReplacementCase struct {
	name              string
	existingKey       string
	requestKey        string
	existingKnownHost string
	requestKnownHost  string
	wantClosed        int
}

var tildeSSHConnectionReplacementTests = []tildeSSHConnectionReplacementCase{
	{
		name:              "key file tilde request matches expanded existing",
		existingKey:       "/remote/home/demo/.ssh/id_ed25519",
		requestKey:        "~/.ssh/id_ed25519",
		existingKnownHost: "/remote/home/demo/.ssh/known_hosts",
		requestKnownHost:  "/remote/home/demo/.ssh/known_hosts",
	},
	{
		name:              "key file expanded request matches tilde existing",
		existingKey:       "~/.ssh/id_ed25519",
		requestKey:        "/remote/home/demo/.ssh/id_ed25519",
		existingKnownHost: "/remote/home/demo/.ssh/known_hosts",
		requestKnownHost:  "/remote/home/demo/.ssh/known_hosts",
	},
	{
		name:              "known hosts tilde request matches expanded existing",
		existingKey:       "/remote/home/demo/.ssh/id_ed25519",
		requestKey:        "/remote/home/demo/.ssh/id_ed25519",
		existingKnownHost: "/remote/home/demo/.ssh/known_hosts",
		requestKnownHost:  "~/.ssh/known_hosts",
	},
	{
		name:              "known hosts expanded request matches tilde existing",
		existingKey:       "/remote/home/demo/.ssh/id_ed25519",
		requestKey:        "/remote/home/demo/.ssh/id_ed25519",
		existingKnownHost: "~/.ssh/known_hosts",
		requestKnownHost:  "/remote/home/demo/.ssh/known_hosts",
	},
	{
		name:              "a different key file is a replacement",
		existingKey:       "/remote/home/demo/.ssh/id_ed25519",
		requestKey:        "/remote/home/demo/.ssh/other_ed25519",
		existingKnownHost: "/remote/home/demo/.ssh/known_hosts",
		requestKnownHost:  "/remote/home/demo/.ssh/known_hosts",
		wantClosed:        1,
	},
	{
		name:              "a different known hosts file is a replacement",
		existingKey:       "/remote/home/demo/.ssh/id_ed25519",
		requestKey:        "/remote/home/demo/.ssh/id_ed25519",
		existingKnownHost: "/remote/home/demo/.ssh/known_hosts",
		requestKnownHost:  "/remote/home/demo/.ssh/other_known_hosts",
		wantClosed:        1,
	},
}

func TestPutConfigSSHConnection_TildeSpellingIsNotAReplacement(t *testing.T) {
	for _, tt := range tildeSSHConnectionReplacementTests {
		t.Run(tt.name, func(t *testing.T) {
			e := newSSHConnectionsEnv(t, fromSSHConfigBlock)
			existing := e.cfg.SSHConnections["secret"]
			existing.KeyFile = tt.existingKey
			existing.KnownHostsFile = tt.existingKnownHost
			e.cfg.SSHConnections["secret"] = existing
			conn := &closeCountingConn{stubTaskConn: stubTaskConn{output: taskCollection("s", "")}}
			useTaskService(e.h, taskCollection("l", ""), map[string]hostexec.Conn{"secret": conn})
			e.h.taskGitLookup = noTaskGit
			getTasks(t, e.h)
			require.Equal(t, 0, conn.closed)
			homedir.SetForTest(t, "/remote/home/demo")
			body, err := json.Marshal(map[string]any{
				"host":             "secret.invalid",
				"user":             "demo",
				"port":             2222,
				"key_file":         tt.requestKey,
				"known_hosts_file": tt.requestKnownHost,
			})
			require.NoError(t, err)

			rec := e.do(t, http.MethodPut, sshConnectionsPath+"/secret", string(body))

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, tt.wantClosed, conn.closed)
		})
	}
}

func TestDeleteConfigSSHConnection_RemovesAndPersists(t *testing.T) {
	e := newSSHConnectionsEnv(t, fromSSHConfigBlock)

	rec := e.do(t, http.MethodDelete, sshConnectionsPath+"/secret", "")

	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.NotContains(t, e.cfg.SSHConnections, "secret")
	assert.NotContains(t, e.reload(t), "secret")
}

func TestDeleteConfigSSHConnection_RefusesToBreakAPane(t *testing.T) {
	e := newSSHConnectionsEnv(t, fromSSHConfigBlock)

	rec := e.do(t, http.MethodDelete, sshConnectionsPath+"/used", "")

	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, responseError(t, rec), `ssh connection "used" is needed by pane one-ssh`)
	assert.Contains(t, e.reload(t), "used")
}

// A pane whose connection is also a ~/.ssh/config Host block keeps working
// without the entry, so the entry can go.
func TestDeleteConfigSSHConnection_PaneFallsBackToSSHConfig(t *testing.T) {
	e := newSSHConnectionsEnv(t, fromSSHConfigBlock+"Host used\n  HostName used.invalid\n")

	rec := e.do(t, http.MethodDelete, sshConnectionsPath+"/used", "")

	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.NotContains(t, e.reload(t), "used")
}

func TestDeleteConfigSSHConnection_UnknownEntryIs404(t *testing.T) {
	e := newSSHConnectionsEnv(t, fromSSHConfigBlock)

	rec := e.do(t, http.MethodDelete, sshConnectionsPath+"/missing", "")

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// A write that fails leaves the running config as it was: the change is
// neither used nor persisted by the next successful save (issue #204).
func TestConfigSSHConnectionRoutes_SaveFailureRollsBack(t *testing.T) {
	for _, route := range []struct{ method, path, body string }{
		{http.MethodPost, sshConnectionsPath, `{"name":"gpu","host":"gpu.invalid","password":"typed-secret"}`},
		{http.MethodPut, sshConnectionsPath + "/secret", `{"host":"moved.invalid","password":"typed-secret"}`},
		{http.MethodDelete, sshConnectionsPath + "/secret", ""},
	} {
		t.Run(route.method, func(t *testing.T) {
			e := newSSHConnectionsEnv(t, fromSSHConfigBlock)
			before := e.reload(t)
			fileops.SetOpsForTest(t, (&fileops.Spy{RenameErr: errors.New("disk full")}).Ops())

			rec := e.do(t, route.method, route.path, route.body)

			assert.Equal(t, http.StatusInternalServerError, rec.Code)
			assert.Contains(t, rec.Body.String(), "failed to save ssh_connections")
			assert.NotContains(t, rec.Body.String(), "typed-secret")
			assert.NotContains(t, rec.Body.String(), "hunter2-original")
			assert.Equal(t, before, e.cfg.SSHConnections)
			assert.Equal(t, before, e.reload(t))
		})
	}
}

func TestPostConfigSSHConnection_UnreadableSSHConfig(t *testing.T) {
	e := newSSHConnectionsEnv(t, "")
	e.h.sshConfigPath = t.TempDir() // a directory: opening it succeeds, reading it fails

	rec := e.do(t, http.MethodPost, sshConnectionsPath, `{"name":"nowhere"}`)

	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	assert.Contains(t, rec.Body.String(), "~/.ssh/config could not be read")
}

func noTaskGit(context.Context, string, string, bool) *taskGitInfo { return nil }

// responseError is the error message of a JSON error response.
func responseError(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		return rec.Body.String()
	}
	return body[responseErrorKey]
}

// Supported non-ASCII and plus keys are URL-escaped by the dialog; routes
// must preserve the exact key for edits and deletes.
func TestConfigSSHConnectionRoutes_FindEscapedNames(t *testing.T) {
	for _, tt := range []struct{ name, escaped string }{
		{"build+1", "build%2B1"},
		{"開発機", url.PathEscape("開発機")},
		{"de\u0301v", url.PathEscape("de\u0301v")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newSSHConnectionsEnv(t, fromSSHConfigBlock)
			body, err := json.Marshal(map[string]string{"name": tt.name, "host": "x.invalid"})
			require.NoError(t, err)
			created := e.do(t, http.MethodPost, sshConnectionsPath, string(body))
			require.Equal(t, http.StatusCreated, created.Code, created.Body.String())

			rec := e.do(t, http.MethodPut, sshConnectionsPath+"/"+tt.escaped, `{"host":"y.invalid"}`)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Equal(t, tt.name, decodeSSHConnectionEntry(t, rec).Name)
			assert.Equal(t, "y.invalid", e.reload(t)[tt.name].Host)

			rec = e.do(t, http.MethodDelete, sshConnectionsPath+"/"+tt.escaped, "")
			require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
			assert.NotContains(t, e.reload(t), tt.name)
		})
	}
}

// An entry can be needed without being named: a ~/.ssh/config Host block's
// ProxyJump resolves through ssh_connections too. Deleting it is refused when
// that would leave a pane or another dashboard host unable to resolve.
func TestDeleteConfigSSHConnection_RefusesToBreakAProxyJump(t *testing.T) {
	const jumpBlock = "Host gpu\n  HostName gpu.invalid\n  ProxyJump bastion\n"
	tests := []struct {
		name      string
		prepare   func(e *sshConnectionsEnv)
		wantError string
	}{
		{
			name: "a pane connects through it",
			prepare: func(e *sshConnectionsEnv) {
				e.cfg.Workspaces.Items[0].Layout.Children[0].Pane.Connection = "gpu"
				e.cfg.SSHConnections = map[string]config.SSHConnection{"bastion": {Host: "bastion.invalid"}}
			},
			wantError: `ssh connection "bastion" is needed by pane one-ssh`,
		},
		{
			name: "an ssh_tmux pane connects through it",
			prepare: func(e *sshConnectionsEnv) {
				pane := e.cfg.Workspaces.Items[0].Layout.Children[0].Pane
				pane.Type, pane.Connection, pane.TmuxSession = config.PaneTypeSSHTmux, "gpu", "main"
				e.cfg.SSHConnections = map[string]config.SSHConnection{"bastion": {Host: "bastion.invalid"}}
			},
			wantError: `ssh connection "bastion" is needed by pane one-ssh`,
		},
		{
			name: "another dashboard host connects through it",
			prepare: func(e *sshConnectionsEnv) {
				e.cfg.Workspaces.Items[0].Layout.Children[0].Pane.Type = config.PaneTypeLocal
				e.cfg.SSHConnections = map[string]config.SSHConnection{"bastion": {Host: "bastion.invalid"}, "gpu": {}}
			},
			wantError: `ssh connection "bastion" is needed by dashboard host gpu`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newSSHConnectionsEnv(t, jumpBlock)
			tt.prepare(e)

			rec := e.do(t, http.MethodDelete, sshConnectionsPath+"/bastion", "")

			assert.Equal(t, http.StatusConflict, rec.Code)
			assert.Contains(t, responseError(t, rec), tt.wantError)
			assert.Contains(t, e.cfg.SSHConnections, "bastion")
		})
	}
}

// The ssh_connections routes and the workspace routes write the same file
// from the same in-memory config. Run under -race, this fails when one of
// them changes the config or writes it while another does; without -race it
// still checks that no route's change is lost from the file.
func TestConfigRoutes_SSHConnectionAndWorkspaceWritesAreSerialized(t *testing.T) {
	e := newSSHConnectionsEnv(t, fromSSHConfigBlock)
	e.cfg.Workspaces.Items = append(e.cfg.Workspaces.Items, config.WorkspaceConfig{
		ID: "two", Title: "Two", Layout: config.LayoutNode{Direction: "horizontal", Children: []config.LayoutChild{
			{Size: 100, Pane: &config.PaneConfig{ID: "two-main", Type: config.PaneTypeLocal}},
		}},
	})
	router := setupRouterWithHandler(e.h)
	send := func(method, path, body string) int {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code
	}

	const rounds = 20
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := range rounds {
			assert.Equal(t, http.StatusCreated,
				send(http.MethodPost, sshConnectionsPath, fmt.Sprintf(`{"name":"host-%d","host":"h%d.invalid"}`, i, i)))
		}
	}()
	go func() {
		defer wg.Done()
		for i := range rounds {
			active := []string{"one", "two"}[i%2]
			assert.Equal(t, http.StatusOK, send(http.MethodPut, "/api/workspaces/active", fmt.Sprintf(`{"id":%q}`, active)))
		}
	}()
	wg.Wait()

	saved := e.reload(t)
	for i := range rounds {
		assert.Contains(t, saved, fmt.Sprintf("host-%d", i))
	}
}

// A {name} that does not unescape is refused before anything is looked up.
// net/http refuses such a request line itself, so the request is built with
// the escaped path set directly, the form chi routes on.
func TestConfigSSHConnectionRoutes_RefuseANameThatDoesNotUnescape(t *testing.T) {
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			e := newSSHConnectionsEnv(t, fromSSHConfigBlock)
			before := e.reload(t)
			req := httptest.NewRequest(method, sshConnectionsPath+"/x", bytes.NewBufferString(`{"host":"x.invalid"}`))
			req.URL.RawPath = sshConnectionsPath + "/%zz"
			rec := httptest.NewRecorder()

			setupRouterWithHandler(e.h).ServeHTTP(rec, req)

			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Equal(t, "invalid ssh connection name in the path", responseError(t, rec))
			assert.Equal(t, before, e.reload(t))
		})
	}
}

// Only ssh and ssh_tmux panes connect anywhere: a connection left on a local
// pane is not a reason to refuse the delete.
func TestDeleteConfigSSHConnection_IgnoresALocalPanesConnection(t *testing.T) {
	e := newSSHConnectionsEnv(t, fromSSHConfigBlock)
	pane := e.cfg.Workspaces.Items[0].Layout.Children[0].Pane
	pane.Type = config.PaneTypeLocal

	rec := e.do(t, http.MethodDelete, sshConnectionsPath+"/used", "")

	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	assert.NotContains(t, e.cfg.SSHConnections, "used")
}

func TestConfigSSHConnectionKeyRuleAtWriteBoundaries(t *testing.T) {
	for _, tc := range []struct {
		key   string
		valid bool
	}{{"build1", true}, {"build.1_x-y", true}, {"build+1", true}, {"開発機", true}, {"de\u0301v", true},
		{"my server", false}, {"build@1", false}, {"build\t1", false}, {"build:1", false}, {"build/1", false}} {
		key := tc.key
		for _, method := range []string{http.MethodPost, http.MethodPut} {
			t.Run(method+"/"+key, func(t *testing.T) {
				e := newSSHConnectionsEnv(t, fromSSHConfigBlock)
				before, err := os.ReadFile(e.path)
				require.NoError(t, err)
				path := sshConnectionsPath
				if method == http.MethodPut {
					if tc.valid {
						next := maps.Clone(e.cfg.SSHConnections)
						next[key] = config.SSHConnection{Host: "before.invalid"}
						e.cfg.SSHConnections = next
					}
					// Invalid path keys must fail validation even though no loaded entry can have them.
					path += "/" + url.PathEscape(key)
				}
				body, err := json.Marshal(map[string]string{"name": key, "host": "after.invalid"})
				require.NoError(t, err)
				rec := e.do(t, method, path, string(body))
				if tc.valid {
					expected := http.StatusCreated
					if method == http.MethodPut {
						expected = http.StatusOK
					}
					require.Equal(t, expected, rec.Code, rec.Body.String())
					require.Equal(t, key, decodeSSHConnectionEntry(t, rec).Name)
					require.Equal(t, "after.invalid", e.reload(t)[key].Host)
				} else {
					require.Equal(t, http.StatusUnprocessableEntity, rec.Code, rec.Body.String())
					require.Contains(t, responseError(t, rec), fmt.Sprintf("%q", key))
					require.Contains(t, responseError(t, rec), "Unicode")
					after, err := os.ReadFile(e.path)
					require.NoError(t, err)
					require.Equal(t, before, after, "rejection must not persist an invalid key")
				}
			})
		}
	}
}
