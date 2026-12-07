package ws

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/session"
)

// wsMockSession implements session.Session for WebSocket handler tests.
//
//nolint:govet // fieldalignment: test-only mock fields are grouped for readability.
type wsMockSession struct {
	id      string
	state   session.State // configurable; defaults to StateConnected
	closed  bool
	out     chan []byte // data sent to WS client (session output)
	in      chan []byte // data received from WS client (session input)
	resizes chan [2]uint16
	readErr error
	// writeErr and resizeErr let a test fail exactly one of the two calls
	// the handler makes on a session; both default to nil, so every
	// pre-existing test is unaffected.
	writeErr  error
	resizeErr error
}

type recordedWrite struct {
	data        []byte
	messageType int
}

type recordingConn struct {
	deadlines   []time.Time
	writes      []recordedWrite
	failAtWrite int
}

func newRecordingConn() *recordingConn {
	return &recordingConn{}
}

func (c *recordingConn) SetWriteDeadline(deadline time.Time) error {
	c.deadlines = append(c.deadlines, deadline)
	return nil
}

func (c *recordingConn) WriteMessage(messageType int, data []byte) error {
	if c.failAtWrite > 0 && len(c.writes)+1 == c.failAtWrite {
		return io.ErrClosedPipe
	}
	c.writes = append(c.writes, recordedWrite{
		messageType: messageType,
		data:        append([]byte(nil), data...),
	})
	return nil
}

func newWsMock(id string) *wsMockSession {
	return &wsMockSession{
		id:      id,
		state:   session.StateConnected,
		out:     make(chan []byte, 64),
		in:      make(chan []byte, 64),
		resizes: make(chan [2]uint16, 8),
	}
}

func (m *wsMockSession) ID() string           { return m.id }
func (m *wsMockSession) Type() session.Type   { return session.TypeLocal }
func (m *wsMockSession) Title() string        { return m.id }
func (m *wsMockSession) State() session.State { return m.state }

func (m *wsMockSession) Read(p []byte) (int, error) {
	data, ok := <-m.out
	if !ok {
		if m.readErr != nil {
			return 0, m.readErr
		}
		return 0, io.EOF
	}
	n := copy(p, data)
	return n, nil
}

func (m *wsMockSession) Write(p []byte) (int, error) {
	if m.writeErr != nil {
		return 0, m.writeErr
	}
	cp := make([]byte, len(p))
	copy(cp, p)
	m.in <- cp
	return len(p), nil
}

func (m *wsMockSession) Resize(cols, rows uint16) error {
	if m.resizeErr != nil {
		return m.resizeErr
	}
	m.resizes <- [2]uint16{cols, rows}
	return nil
}

func (m *wsMockSession) Close() error {
	if !m.closed {
		m.closed = true
		close(m.out)
	}
	return nil
}

func setupWSServer(mgr *session.Manager) *httptest.Server {
	h := NewHandler(mgr)
	r := chi.NewRouter()
	r.Get("/ws/{sessionID}", h.ServeHTTP)
	return httptest.NewServer(r)
}

func wsURL(srv *httptest.Server, sessionID string) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/" + sessionID
}

func TestWS_NonexistentSession_404(t *testing.T) {
	srv := setupWSServer(session.NewManager())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/ws/missing")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestWS_Connect_ReceivesConnectedStatus(t *testing.T) {
	mgr := session.NewManager()
	sess := newWsMock("s1")
	mgr.Add(sess)

	srv := setupWSServer(mgr)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "s1"), nil)
	require.NoError(t, err)
	defer conn.Close()
	defer sess.Close() // unblocks Read() goroutine so handler exits without 2s wait

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, data, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, websocket.TextMessage, msgType)
	var msg ControlMessage
	require.NoError(t, json.Unmarshal(data, &msg))
	assert.Equal(t, "status", msg.Type)
	assert.Equal(t, "connected", msg.State)
}

func TestWS_BinaryFrame_WrittenToSession(t *testing.T) {
	mgr := session.NewManager()
	sess := newWsMock("s1")
	mgr.Add(sess)

	srv := setupWSServer(mgr)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "s1"), nil)
	require.NoError(t, err)
	defer conn.Close()
	defer sess.Close()

	// Drain the initial status message
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	conn.ReadMessage()

	input := []byte("hello terminal")
	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, input))

	select {
	case got := <-sess.in:
		assert.Equal(t, input, got)
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for session input")
	}
}

func TestWS_SessionOutput_ReceivedAsBinary(t *testing.T) {
	mgr := session.NewManager()
	sess := newWsMock("s1")
	mgr.Add(sess)

	srv := setupWSServer(mgr)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "s1"), nil)
	require.NoError(t, err)
	defer conn.Close()
	defer sess.Close()

	// Drain the initial status message
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	conn.ReadMessage()

	// Send output from the session side
	sess.out <- []byte("terminal output")

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, data, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, websocket.BinaryMessage, msgType)
	assert.Equal(t, []byte("terminal output"), data)
}

func TestWS_ReplayFramesWrapBufferedOutput(t *testing.T) {
	mgr := session.NewManager()
	sess := newWsMock("s1")
	mgr.Add(sess)
	sess.out <- []byte("buffered prompt")
	time.Sleep(50 * time.Millisecond)

	srv := setupWSServer(mgr)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "s1"), nil)
	require.NoError(t, err)
	defer conn.Close()
	defer sess.Close()

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, data, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, websocket.TextMessage, msgType)

	var connected ControlMessage
	require.NoError(t, json.Unmarshal(data, &connected))
	assert.Equal(t, "status", connected.Type)
	assert.Equal(t, "connected", connected.State)

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, data, err = conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, websocket.TextMessage, msgType)

	var replayStart ControlMessage
	require.NoError(t, json.Unmarshal(data, &replayStart))
	assert.Equal(t, "replay", replayStart.Type)
	assert.Equal(t, "start", replayStart.State)

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, data, err = conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, websocket.BinaryMessage, msgType)
	assert.Equal(t, []byte("buffered prompt"), data)

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, data, err = conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, websocket.TextMessage, msgType)

	var replayEnd ControlMessage
	require.NoError(t, json.Unmarshal(data, &replayEnd))
	assert.Equal(t, "replay", replayEnd.Type)
	assert.Equal(t, "end", replayEnd.State)
}

func TestWS_SkipsReplayFramesWhenSnapshotEmpty(t *testing.T) {
	mgr := session.NewManager()
	sess := newWsMock("s1")
	mgr.Add(sess)

	srv := setupWSServer(mgr)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "s1"), nil)
	require.NoError(t, err)
	defer conn.Close()
	defer sess.Close()

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, data, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, websocket.TextMessage, msgType)

	var connected ControlMessage
	require.NoError(t, json.Unmarshal(data, &connected))
	assert.Equal(t, "status", connected.Type)
	assert.Equal(t, "connected", connected.State)

	sess.out <- []byte("live output")

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, data, err = conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, websocket.BinaryMessage, msgType)
	assert.Equal(t, []byte("live output"), data)
}

func TestWS_ReplayEndWriteFailureDetected(t *testing.T) {
	recorder := newRecordingConn()
	recorder.failAtWrite = 2

	ok := writeControlMessage(recorder, ControlMessage{Type: "replay", State: "start"})
	require.True(t, ok)

	ok = writeControlMessage(recorder, ControlMessage{Type: "replay", State: "end"})
	require.False(t, ok)

	require.Len(t, recorder.writes, 1)
	assert.Equal(t, websocket.TextMessage, recorder.writes[0].messageType)

	var replayStart ControlMessage
	require.NoError(t, json.Unmarshal(recorder.writes[0].data, &replayStart))
	assert.Equal(t, "replay", replayStart.Type)
	assert.Equal(t, "start", replayStart.State)
}

func TestWS_SendsDisconnectedStatusWhenSessionStreamEndsWithReadError(t *testing.T) {
	mgr := session.NewManager()
	sess := newWsMock("s1")
	sess.state = session.StateDisconnected
	sess.readErr = io.ErrUnexpectedEOF
	mgr.Add(sess)
	close(sess.out)
	time.Sleep(50 * time.Millisecond)

	srv := setupWSServer(mgr)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "s1"), nil)
	require.NoError(t, err)
	defer conn.Close()

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, data, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, websocket.TextMessage, msgType)

	var connected ControlMessage
	require.NoError(t, json.Unmarshal(data, &connected))
	assert.Equal(t, "connected", connected.State)

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, data, err = conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, websocket.TextMessage, msgType)

	var disconnected ControlMessage
	require.NoError(t, json.Unmarshal(data, &disconnected))
	assert.Equal(t, "disconnected", disconnected.State)
}

func TestWS_SendsExitedStatusWhenSessionStreamEndsExplicitly(t *testing.T) {
	mgr := session.NewManager()
	sess := newWsMock("s1")
	sess.state = session.StateExited
	mgr.Add(sess)
	close(sess.out)
	time.Sleep(50 * time.Millisecond)

	srv := setupWSServer(mgr)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "s1"), nil)
	require.NoError(t, err)
	defer conn.Close()

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, err = conn.ReadMessage()
	require.NoError(t, err)

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	msgType, data, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, websocket.TextMessage, msgType)

	var exited ControlMessage
	require.NoError(t, json.Unmarshal(data, &exited))
	assert.Equal(t, "exited", exited.State)
}

func TestWS_ResizeMessage_ResizesSession(t *testing.T) {
	mgr := session.NewManager()
	sess := newWsMock("s1")
	mgr.Add(sess)

	srv := setupWSServer(mgr)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "s1"), nil)
	require.NoError(t, err)
	defer conn.Close()
	defer sess.Close()

	// Drain status
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	conn.ReadMessage()

	msg := ControlMessage{Type: "resize", Cols: 120, Rows: 40}
	data, _ := json.Marshal(msg)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, data))

	select {
	case size := <-sess.resizes:
		assert.Equal(t, uint16(120), size[0])
		assert.Equal(t, uint16(40), size[1])
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for resize")
	}
}

func TestWS_ResizeWithZeroCols_Ignored(t *testing.T) {
	mgr := session.NewManager()
	sess := newWsMock("s1")
	mgr.Add(sess)

	srv := setupWSServer(mgr)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "s1"), nil)
	require.NoError(t, err)
	defer conn.Close()
	defer sess.Close()

	// Drain status
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	conn.ReadMessage()

	// Send resize with cols=0 and rows=0 — should be ignored
	msg := ControlMessage{Type: "resize", Cols: 0, Rows: 0}
	data, _ := json.Marshal(msg)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, data))

	select {
	case size := <-sess.resizes:
		t.Fatalf("unexpected resize received: %v", size)
	case <-time.After(100 * time.Millisecond):
		// expected: no resize was sent
	}
}

func TestWS_Write_ToExitedSession_Silent(t *testing.T) {
	mgr := session.NewManager()
	sess := newWsMock("s1")
	sess.state = session.StateExited
	mgr.Add(sess)

	srv := setupWSServer(mgr)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "s1"), nil)
	require.NoError(t, err)
	defer conn.Close()
	defer sess.Close()

	// Drain the initial status message
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	conn.ReadMessage()

	// Send a binary frame to an exited session
	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, []byte("hello")))

	// The session must NOT receive the write
	select {
	case got := <-sess.in:
		t.Fatalf("unexpected write to exited session: %v", got)
	case <-time.After(100 * time.Millisecond):
		// expected: input was silently discarded
	}
}

func TestWS_InvalidJSON_Ignored(t *testing.T) {
	mgr := session.NewManager()
	sess := newWsMock("s1")
	mgr.Add(sess)

	srv := setupWSServer(mgr)
	defer srv.Close()

	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv, "s1"), nil)
	require.NoError(t, err)
	defer conn.Close()
	defer sess.Close()

	// Drain status
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	conn.ReadMessage()

	// Invalid JSON should be silently ignored
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("not json at all")))

	// A valid resize sent after the bad frame must still be processed
	msg := ControlMessage{Type: "resize", Cols: 80, Rows: 24}
	data, _ := json.Marshal(msg)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, data))

	select {
	case size := <-sess.resizes:
		assert.Equal(t, uint16(80), size[0])
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for resize after invalid JSON")
	}
}

func TestCheckOrigin(t *testing.T) {
	tests := []struct {
		name   string
		origin string
		host   string
		want   bool
	}{
		{
			name:   "same host allowed",
			origin: "http://localhost:8080",
			host:   "localhost:8080",
			want:   true,
		},
		{
			name:   "different external host rejected",
			origin: "http://evil.com",
			host:   "localhost:8080",
			want:   false,
		},
		{
			name:   "no origin header allowed (non-browser client)",
			origin: "",
			host:   "localhost:8080",
			want:   true,
		},
		{
			name:   "invalid origin URL rejected",
			origin: "://not-a-url",
			host:   "localhost:8080",
			want:   false,
		},
		{
			name:   "same ip host allowed",
			origin: "http://127.0.0.1:8080",
			host:   "127.0.0.1:8080",
			want:   true,
		},
		{
			name:   "cross-port loopback rejected",
			origin: "http://localhost:5173",
			host:   "localhost:8080",
			want:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/ws/test", nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			req.Host = tc.host
			assert.Equal(t, tc.want, checkOrigin(req))
		})
	}
}
