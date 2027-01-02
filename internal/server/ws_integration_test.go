package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/cachedir"
	"panemux/internal/homedir"
	"panemux/internal/ports"
	"panemux/internal/session"
)

// This file is the /ws half of gate G3(a) in docs/engineering/quality-gates.md, and
// issue #191's item (a). api_integration_test.go closed the /api half: every
// HTTP route is driven through the router server.New() actually builds. The
// two WebSocket routes had nothing equivalent — route_table_test.go reported
// that the terminal and event-stream routes were *registered*, but no test
// ever completed a handshake or exchanged a frame through the production
// wiring.
//
// internal/ws has handler tests, and they are good ones, but they mount the
// handler on a router they build themselves. That is exactly the shape issue
// #178 found: 161 tests passing against a router that does not exist in
// production. A handler test cannot see the middleware stack or the separation
// between /ws/events and the terminal routes.
//
// Everything here goes through httptest.NewServer over a real TCP listener
// rather than httptest.ResponseRecorder: a WebSocket upgrade needs
// http.Hijacker, which a recorder does not implement, so an in-memory
// request cannot reach the handshake this file is about.

// wsReadTimeout bounds every frame read below. Long enough that a loaded CI
// runner does not fail on scheduling alone, short enough that a genuinely
// wedged handler fails the test rather than the package timeout.
const wsReadTimeout = 5 * time.Second

// wsEnv is one hermetic server, published on a real listener.
type wsEnv struct {
	srv  *Server
	http *httptest.Server
	mgr  *session.Manager
	home string
}

// newWSEnv builds a server from the same New() the binary calls.
//
// The home- and cache-directory seams point into a temp directory for the
// same reason newAPIEnv does it: nothing here may read or write the
// developer's own files.
func newWSEnv(t *testing.T) *wsEnv {
	t.Helper()
	home := t.TempDir()

	homedir.SetForTest(t, home)
	// A second seam, not a second spelling of the same one: os.UserCacheDir
	// resolves without ever consulting os.UserHomeDir. See newAPIEnv.
	cachedir.SetForTest(t, filepath.Join(home, ".cache"))

	mgr := session.NewManager()
	srv := New(testConfigWithToken(integrationToken), mgr, emptyFS)
	ts := httptest.NewServer(srv.httpSrv.Handler)

	t.Cleanup(func() {
		ts.Close()
		mgr.CloseAll()
		_ = srv.Shutdown(context.Background())
	})

	return &wsEnv{srv: srv, http: ts, mgr: mgr, home: home}
}

// get issues a plain GET with the token, as an authenticated client would.
func (e *wsEnv) get(t *testing.T, path string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, e.http.URL+path, http.NoBody)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+integrationToken)
	return http.DefaultClient.Do(req) //nolint:gosec // G704: httptest server URL
}

func (e *wsEnv) wsURL(path string) string {
	return "ws" + strings.TrimPrefix(e.http.URL, "http") + path
}

// dial completes a real handshake against the real router. It returns the
// handshake response alongside the connection so a rejected upgrade can be
// asserted on its status code; conn is nil in that case. With no
// subprotocols it offers the token, as the browser does.
func (e *wsEnv) dial(t *testing.T, path string, subprotocols ...string) (*websocket.Conn, *http.Response) {
	t.Helper()
	if len(subprotocols) == 0 {
		subprotocols = []string{integrationToken}
	}

	dialer := websocket.Dialer{
		HandshakeTimeout: wsReadTimeout,
		Subprotocols:     subprotocols,
	}
	conn, resp, err := dialer.Dial(e.wsURL(path), nil)
	if err != nil {
		require.NotNil(t, resp, "dial failed before a response was received: %v", err)
		return nil, resp
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn, resp
}

// readFrame reads one frame with a deadline, so a handler that never writes
// fails this test rather than the whole package.
func readFrame(t *testing.T, conn *websocket.Conn) (int, []byte) {
	t.Helper()

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(wsReadTimeout)))
	msgType, data, err := conn.ReadMessage()
	require.NoError(t, err, "reading a frame from the real router")
	return msgType, data
}

// readControl reads one frame and requires it to be a JSON control message.
func readControl(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()

	msgType, data := readFrame(t, conn)
	require.Equal(t, websocket.TextMessage, msgType, "control frames are text: %s", data)

	var msg map[string]any
	require.NoError(t, json.Unmarshal(data, &msg), "control frame must be JSON: %s", data)
	return msg
}

// ── A fake session, added straight to the real manager ────────────────────
//
// session.Manager.Add takes the session.Session interface, so the pane below
// travels the same Subscribe/replay/pump path a real PTY pane does without a
// real PTY. That matters for what this file is testing: a real local pane's
// output arrives whenever the shell decides to emit it, which would make the
// replay and exit assertions timing-dependent. The pane's realism is
// api_integration_test.go's job (POST /api/sessions creates a genuine one);
// this file's job is the route, the handshake, and the frames.

// wsFakeSession is a session.Session whose output, state and resize calls the
// test drives directly.
//
//nolint:govet // fieldalignment: test-only fields grouped for readability
type wsFakeSession struct {
	id      string
	state   session.State
	out     chan []byte
	in      chan []byte
	resizes chan [2]uint16
	// pending is the remainder of the last chunk taken off out. It exists
	// because Read must behave like the io.Reader it stands in for — see
	// its doc comment.
	pending []byte
	closed  bool
}

func newWSFakeSession(id string) *wsFakeSession {
	return &wsFakeSession{
		id:      id,
		state:   session.StateConnected,
		out:     make(chan []byte, 16),
		in:      make(chan []byte, 16),
		resizes: make(chan [2]uint16, 4),
	}
}

func (s *wsFakeSession) ID() string           { return s.id }
func (s *wsFakeSession) Type() session.Type   { return session.TypeLocal }
func (s *wsFakeSession) Title() string        { return s.id }
func (s *wsFakeSession) State() session.State { return s.state }

// Read behaves like the io.Reader every real session.Session is: it fills p
// as far as it goes and keeps the rest for the next call.
//
// The obvious one-liner — take a chunk off the channel and `return copy(p,
// data), nil` — silently drops everything past len(p), and managedSession.pump
// reads through a fixed 4096-byte buffer, so a 5000-byte chunk arrived as 4096
// bytes with no error and no second read. Nothing in this file pushes that
// much today, which is exactly why it was worth fixing before something did:
// the natural next test here is the 256KB replay bound driven through the real
// router, and written against a truncating fake it would have asserted
// successfully against a truncated value. A test that passes while measuring
// the wrong thing is worse than an absent one, and this file exists precisely
// because the unit-level fakes were not trusted to represent the transport.
func (s *wsFakeSession) Read(p []byte) (int, error) {
	if len(s.pending) == 0 {
		data, ok := <-s.out
		if !ok {
			return 0, io.EOF
		}
		s.pending = data
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

func (s *wsFakeSession) Write(p []byte) (int, error) {
	s.in <- append([]byte(nil), p...)
	return len(p), nil
}

func (s *wsFakeSession) Resize(cols, rows uint16) error {
	s.resizes <- [2]uint16{cols, rows}
	return nil
}

func (s *wsFakeSession) Close() error {
	if !s.closed {
		s.closed = true
		close(s.out)
	}
	return nil
}

// addFakePane registers a fake pane with the real manager and guarantees it
// is removed, which is what unblocks the handler's own goroutines.
func (e *wsEnv) addFakePane(t *testing.T, id string) *wsFakeSession {
	t.Helper()

	sess := newWSFakeSession(id)
	e.mgr.Add(sess)
	t.Cleanup(func() { _ = e.mgr.Remove(id) })
	return sess
}

// waitForBufferedOutput blocks until the manager's replay buffer for id is
// non-empty. The pump goroutine copies session output into that buffer
// asynchronously, so a test that connects immediately after writing would
// race it — and would then silently assert the *absence* of the replay
// frames it is trying to cover.
func (e *wsEnv) waitForBufferedOutput(t *testing.T, id string) {
	t.Helper()

	require.Eventually(t, func() bool {
		snapshot, _, unsubscribe, ok := e.mgr.Subscribe(id)
		if !ok {
			return false
		}
		unsubscribe()
		return len(snapshot) > 0
	}, wsReadTimeout, 10*time.Millisecond, "the manager never buffered the pane's output")
}

// ── terminal WebSockets ──────────────────────────────────────────────────

func TestWSIntegration_TerminalRoute_UnknownPane_404(t *testing.T) {
	e := newWSEnv(t)

	resp, err := e.get(t, "/ws/missing")
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	// chi's own 404 body is "404 page not found"; this one comes from the
	// ws handler, which is what proves the request reached it.
	assert.Contains(t, string(body), "session not found")
}

func TestWSIntegration_TerminalRoute_StreamsBothDirections(t *testing.T) {
	e := newWSEnv(t)
	sess := e.addFakePane(t, "pane-stream")

	conn, resp := e.dial(t, "/ws/pane-stream")
	require.NotNil(t, conn)
	assert.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)

	assert.Equal(t, map[string]any{"type": "status", "state": "connected"}, readControl(t, conn))

	// Server -> browser: terminal output arrives as a binary frame.
	sess.out <- []byte("hello from the pty")
	msgType, data := readFrame(t, conn)
	assert.Equal(t, websocket.BinaryMessage, msgType)
	assert.Equal(t, "hello from the pty", string(data))

	// Browser -> server: a binary frame is keystrokes for the pane.
	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, []byte("ls -la\r")))
	select {
	case got := <-sess.in:
		assert.Equal(t, "ls -la\r", string(got))
	case <-time.After(wsReadTimeout):
		t.Fatal("the pane never received the keystrokes")
	}

	// Browser -> server: a text frame is a control message. resize is the
	// only one the handler acts on today.
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":120,"rows":40}`)))
	select {
	case got := <-sess.resizes:
		assert.Equal(t, [2]uint16{120, 40}, got)
	case <-time.After(wsReadTimeout):
		t.Fatal("the pane was never resized")
	}
}

// Output larger than managedSession.pump's 4096-byte read buffer must arrive
// whole. This is the case that makes wsFakeSession.Read's remainder handling
// load-bearing rather than pedantic — without it the client sees a truncated
// prefix and nothing reports an error.
func TestWSIntegration_TerminalRoute_StreamsOutputLargerThanThePumpBuffer(t *testing.T) {
	e := newWSEnv(t)
	sess := e.addFakePane(t, "pane-bulk")

	conn, _ := e.dial(t, "/ws/pane-bulk")
	require.NotNil(t, conn)
	require.Equal(t, map[string]any{"type": "status", "state": "connected"}, readControl(t, conn))

	// Deliberately not a multiple of the pump's buffer, so a fake that
	// truncated at the boundary could not pass by coincidence.
	payload := make([]byte, 5000)
	for i := range payload {
		payload[i] = byte('a' + i%26)
	}
	sess.out <- payload

	var got []byte
	for len(got) < len(payload) {
		msgType, data := readFrame(t, conn)
		require.Equal(t, websocket.BinaryMessage, msgType)
		got = append(got, data...)
	}
	assert.Equal(t, payload, got, "the pane's output must arrive whole, in order")
}

func TestWSIntegration_TerminalRoute_ReplaysBufferedOutputOnReconnect(t *testing.T) {
	e := newWSEnv(t)
	sess := e.addFakePane(t, "pane-replay")

	// Output produced while no browser is attached is what the replay
	// buffer exists for: a workspace switch must not show a blank xterm.
	sess.out <- []byte("prompt$ ")
	e.waitForBufferedOutput(t, "pane-replay")

	conn, _ := e.dial(t, "/ws/pane-replay")
	require.NotNil(t, conn)

	assert.Equal(t, map[string]any{"type": "status", "state": "connected"}, readControl(t, conn))
	assert.Equal(t, map[string]any{"type": "replay", "state": "start", "reset": true}, readControl(t, conn))

	msgType, data := readFrame(t, conn)
	assert.Equal(t, websocket.BinaryMessage, msgType)
	assert.Equal(t, "prompt$ ", string(data))

	assert.Equal(t, map[string]any{"type": "replay", "state": "end"}, readControl(t, conn))
}

func TestWSIntegration_TerminalRoute_ReportsFinalStateWhenThePaneExits(t *testing.T) {
	e := newWSEnv(t)
	sess := e.addFakePane(t, "pane-exit")

	conn, _ := e.dial(t, "/ws/pane-exit")
	require.NotNil(t, conn)
	assert.Equal(t, map[string]any{"type": "status", "state": "connected"}, readControl(t, conn))

	// The shell exiting is the pane's stream ending, which is what the
	// dashboard learns about only through this final status frame.
	sess.state = session.StateExited
	require.NoError(t, sess.Close())

	assert.Equal(t, map[string]any{"type": "status", "state": "exited"}, readControl(t, conn))
}

// ── /ws/events ──────────────────────────────────────────────────────

// useLocalTaskCollection points the server's task collector at a canned
// panemux-host collection, so the stream does not read the machine running
// the suite.
func (e *wsEnv) useLocalTaskCollection(out string) {
	e.srv.api.SetTaskService(composedTaskService(
		serverTaskTestOptions{},
		nil,
		func(context.Context, string) ([]byte, error) { return []byte(out), nil },
		nil,
	))
}

// The stream is reachable through the real router on its canonical path and
// its legacy alias, and starts with a snapshot. A pane whose id is "tasks"
// cannot take the alias: the legacy terminal route matches one segment, and the alias's
// path has two.
func TestWSIntegration_TaskEventsRoute_StreamsASnapshotBesideAPaneNamedTasks(t *testing.T) {
	e := newWSEnv(t)
	e.useLocalTaskCollection(fixtureLocalTaskCollection)
	e.addFakePane(t, "tasks")

	for _, path := range []string{"/ws/events", "/ws/tasks/events"} {
		conn, _ := e.dial(t, path)
		require.NotNil(t, conn, path)
		snap := readControl(t, conn)
		assert.Equal(t, "snapshot", snap["type"], path)
		_ = conn.Close()
	}

	pane, _ := e.dial(t, "/ws/tasks")
	require.NotNil(t, pane, "the pane route still serves the pane named tasks")
}

// A pane named events predates the event stream's canonical one-segment
// route. Its terminal uses the collision-free terminal route, while the
// event stream keeps /ws/events.
func TestWSIntegration_TerminalRoute_ServesAPaneNamedEvents(t *testing.T) {
	e := newWSEnv(t)
	e.useLocalTaskCollection(fixtureLocalTaskCollection)
	e.addFakePane(t, "events")

	pane, _ := e.dial(t, "/ws/terminal/events")
	require.NotNil(t, pane)
	assert.Equal(t, "connected", readControl(t, pane)["state"])

	stream, _ := e.dial(t, "/ws/events")
	require.NotNil(t, stream)
	assert.Equal(t, "snapshot", readControl(t, stream)["type"])
}

// A probe answer reaches the stream as a value frame rather than a task-list
// touch. The callback wiring is the same as production composition; the local
// runner is the seam the fixture uses to keep the probe deterministic.
func TestWSIntegration_TaskEventsRoute_PublishesAvailability(t *testing.T) {
	e := newWSEnv(t)
	runLocal := func(_ context.Context, script string) ([]byte, error) {
		if strings.Contains(script, fixtureProbeHeader) {
			return []byte(fixtureProbeHeader +
				"\ncli agy found\ncli claude found\ncli codex missing\ncli devin found\n::end\n"), nil
		}
		return []byte(fixtureLocalTaskCollection), nil
	}
	e.srv.api.SetTaskService(composedTaskService(serverTaskTestOptions{
		ProbeChanged:         e.srv.api.PublishAvailability,
		AvailabilityObserved: e.srv.api.PublishAvailability,
	}, nil, runLocal, nil))

	conn, _ := e.dial(t, "/ws/events")
	require.NotNil(t, conn)
	assert.Equal(t, "snapshot", readControl(t, conn)["type"])
	resp, err := e.get(t, "/api/tasks")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NoError(t, resp.Body.Close())

	var codexResume map[string]any
	for range 20 {
		frame := readControl(t, conn)
		if frame["type"] != "availability" {
			continue
		}
		assert.Equal(t, "", frame["host"])
		items, ok := frame["availability"].([]any)
		require.True(t, ok, "availability must be an array: %#v", frame["availability"])
		for _, item := range items {
			entry, ok := item.(map[string]any)
			if ok && entry["agent"] == "codex" && entry["capability"] == "resume" {
				codexResume = entry
			}
		}
		if codexResume["reason"] == "cli_missing" {
			break
		}
	}
	require.NotNil(t, codexResume, "codex resume availability missing from the stream")
	assert.Equal(t, "unavailable", codexResume["status"])
	assert.Equal(t, "cli_missing", codexResume["reason"])
}

// Cross-site requests are refused before upgrading, through the real router.
func TestWSIntegration_TaskEventsRoute_RefusesCrossSite(t *testing.T) {
	e := newWSEnv(t)
	e.useLocalTaskCollection(fixtureLocalTaskCollection)

	dialer := websocket.Dialer{HandshakeTimeout: wsReadTimeout}
	for _, path := range []string{"/ws/events", "/ws/tasks/events"} {
		for _, header := range []http.Header{
			{"Origin": {"https://evil.example"}},
			{"Sec-Fetch-Site": {"cross-site"}},
		} {
			conn, resp, err := dialer.Dial(e.wsURL(path), header)
			require.Error(t, err, path)
			require.Nil(t, conn, path)
			assert.Equal(t, http.StatusForbidden, resp.StatusCode, path)
		}
	}
}

func TestWSIntegration_AllStreams_OriginGuard(t *testing.T) {
	e := newWSEnv(t)
	e.addFakePane(t, "pane-demo")
	e.useLocalTaskCollection(fixtureLocalTaskCollection)
	for _, path := range []string{"/ws/terminal/pane-demo", "/ws/pane-demo", "/ws/events", "/ws/tasks/events"} {
		for name, headers := range map[string]http.Header{
			"own":                               {"Origin": {e.http.URL}},
			"CLI":                               {},
			"browser without origin":            {"Sec-Fetch-Site": {"same-origin"}, "Referer": {e.http.URL + "/tasks"}},
			"browser missing referer":           {"Sec-Fetch-Site": {"same-origin"}},
			"browser foreign referer":           {"Referer": {"http://127.0.0.1:1/"}},
			"direct navigation":                 {"Sec-Fetch-Site": {"none"}},
			"null":                              {"Origin": {"null"}},
			"duplicate":                         {"Origin": {e.http.URL, e.http.URL}},
			"other port":                        {"Origin": {"http://127.0.0.1:1"}},
			"same-site":                         {"Origin": {e.http.URL}, "Sec-Fetch-Site": {"same-site"}},
			"cross-site":                        {"Sec-Fetch-Site": {"cross-site"}},
			"metadata does not override origin": {"Origin": {"http://127.0.0.1:1"}, "Sec-Fetch-Site": {"same-origin"}},
		} {
			t.Run(path+"/"+name, func(t *testing.T) {
				dialer := websocket.Dialer{HandshakeTimeout: wsReadTimeout, Subprotocols: []string{integrationToken}}
				conn, resp, err := dialer.Dial(e.wsURL(path), headers)
				if name == "own" || name == "CLI" || name == "browser without origin" {
					require.NoError(t, err)
					require.NotNil(t, conn)
					_ = conn.Close()
				} else {
					require.Error(t, err)
					require.Nil(t, conn)
					require.NotNil(t, resp)
					assert.Equal(t, 403, resp.StatusCode)
				}
			})
		}
	}
	// The guard runs even before a missing session can be looked up.
	req := httptest.NewRequest("GET", "/ws/missing", nil)
	req.Header.Set("Origin", "http://other.test")
	rec := httptest.NewRecorder()
	e.srv.httpSrv.Handler.ServeHTTP(rec, req)
	assert.Equal(t, 403, rec.Code)
}

func TestDiagnosticsNeverExposeTerminalContent(t *testing.T) {
	e := newWSEnv(t)
	const (
		paneSentinel   = "pane-secret-8d4f"
		inputSentinel  = "keystroke-secret-9c31"
		outputSentinel = "pty-output-secret-71ad"
	)
	sess := e.addFakePane(t, paneSentinel)
	conn, resp := e.dial(t, "/ws/terminal/"+paneSentinel)
	require.NotNil(t, conn)
	assert.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)
	_ = readControl(t, conn)

	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, []byte(inputSentinel)))
	select {
	case <-sess.in:
	case <-time.After(wsReadTimeout):
		t.Fatal("the pane never received the sentinel keystrokes")
	}
	sess.out <- []byte(outputSentinel)
	msgType, data := readFrame(t, conn)
	require.Equal(t, websocket.BinaryMessage, msgType)
	require.Equal(t, outputSentinel, string(data))

	response, err := e.get(t, "/api/diagnostics")
	require.NoError(t, err)
	defer response.Body.Close() //nolint:errcheck
	require.Equal(t, http.StatusOK, response.StatusCode)
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	for _, sentinel := range []string{paneSentinel, inputSentinel, outputSentinel} {
		assert.NotContains(t, string(body), sentinel)
	}

	var snapshot ports.DiagnosticsSnapshot
	require.NoError(t, json.Unmarshal(body, &snapshot))
	require.Len(t, snapshot.Hosts, 1)
	traffic := snapshot.Hosts[0].Traffic
	assert.Equal(t, uint64(len(inputSentinel)), traffic[ports.DiagnosticTerminalInput].Bytes)
	assert.Equal(t, uint64(1), traffic[ports.DiagnosticTerminalInput].Writes)
	assert.Equal(t, uint64(len(outputSentinel)), traffic[ports.DiagnosticTerminalOutput].Bytes)
	assert.Equal(t, uint64(1), traffic[ports.DiagnosticTerminalOutput].Writes)
}
