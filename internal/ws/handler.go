// Package ws provides the WebSocket handler that bridges terminal sessions to the browser.
package ws

import (
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"

	"panemux/internal/ports"
	"panemux/internal/requestsecurity"
	"panemux/internal/session"
)

const wsReadLimitBytes = 1 << 20 // 1 MB
const terminalWriteTimeout = 5 * time.Second
const terminalCoalesceDelay = 4 * time.Millisecond
const terminalFrameBytes = 32 * 1024

const (
	controlMessageTypeResize = "resize"
	controlMessageTypeReplay = "replay"
	controlMessageTypePause  = "pause"
	controlMessageTypeResume = "resume"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     checkOrigin,
}

// checkOrigin uses the same browser authority policy as guarded APIs.
func checkOrigin(r *http.Request) bool { return requestsecurity.Allowed(r) }

// ControlMessage is a JSON control frame exchanged over WebSocket.
type ControlMessage struct {
	Type    string `json:"type"`
	State   string `json:"state,omitempty"`
	Message string `json:"message,omitempty"`
	Cols    uint16 `json:"cols,omitempty"`
	Rows    uint16 `json:"rows,omitempty"`
	Reset   bool   `json:"reset,omitempty"`
}

type messageWriter interface {
	SetWriteDeadline(time.Time) error
	WriteMessage(messageType int, data []byte) error
}

// Handler handles WebSocket connections for terminal sessions.
type Handler struct {
	manager     *session.Manager
	diagnostics ports.DiagnosticsRecorder
}

// NewHandler creates a new WebSocket handler. A diagnostics recorder may be
// supplied by composition; unit tests for the websocket protocol may omit it.
func NewHandler(manager *session.Manager, recorders ...ports.DiagnosticsRecorder) *Handler {
	h := &Handler{manager: manager}
	if len(recorders) > 0 {
		h.diagnostics = recorders[0]
	}
	return h
}

// ServeHTTP handles GET /ws/terminal/{sessionID} and its compatibility alias /ws/{sessionID}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if requestsecurity.Refuse(w, r) {
		return
	}
	sessionID := chi.URLParam(r, "sessionID")

	sess := h.sessionForRequest(w, sessionID)
	if sess == nil {
		return
	}

	snapshot, updates, unsubscribe, ok := h.manager.Subscribe(sessionID)
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	defer unsubscribe()

	conn, err := upgrader.Upgrade(w, r, tokenProtocolHeader(r))
	if err != nil {
		//nolint:gosec // G706: sessionID is a config-defined identifier
		log.Printf("ws upgrade error for session %s: %v", sessionID, err)
		return
	}
	defer conn.Close() //nolint:errcheck
	conn.SetReadLimit(wsReadLimitBytes)

	controls := make(chan string, 1)
	stop := make(chan struct{})
	done := h.pipeTerminalToWebSocket(conn, sess, snapshot, updates, sessionID, controls, stop)
	h.pipeWebSocketToTerminal(conn, sess, sessionID, controls)
	close(stop)
	_ = conn.Close()
	waitForTerminalPipe(done)
}

func (h *Handler) sessionForRequest(w http.ResponseWriter, sessionID string) session.Session {
	sess, ok := h.manager.Get(sessionID)
	if !ok {
		http.Error(w, "session not found", http.StatusNotFound)
		return nil
	}
	return sess
}

func (h *Handler) pipeTerminalToWebSocket(
	conn *websocket.Conn,
	sess session.Session,
	snapshot []byte,
	updates <-chan []byte,
	sessionID string,
	controls <-chan string,
	stop <-chan struct{},
) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer conn.Close() //nolint:errcheck // writer failure must unblock the independent input reader
		h.sendStatus(conn, "connected")
		h.forwardTerminalOutput(conn, sess, snapshot, updates, sessionID, controls, stop)
	}()
	return done
}

func (h *Handler) forwardTerminalOutput(
	conn messageWriter,
	sess session.Session,
	snapshot []byte,
	updates <-chan []byte,
	sessionID string,
	controls <-chan string,
	stop <-chan struct{},
) {
	if !h.initialReplay(conn, sess, snapshot, updates, sessionID) {
		return
	}

	paused := false
	for {
		live := updates
		if paused {
			live = nil
		}
		select {
		case <-stop:
			return
		case control := <-controls:
			if !writeControlMessage(conn, ControlMessage{Type: control}) {
				return
			}
			paused = control == controlMessageTypePause
			if !paused && !h.resyncOutput(conn, sess, updates, sessionID) {
				return
			}
		case chunk, ok := <-live:
			if !ok {
				if sess.State() != session.StateConnected {
					//nolint:gosec // G706: sessionID is a config-defined identifier
					log.Printf("session %s stream closed in state %s", sessionID, sess.State())
				}
				h.sendStatus(conn, string(sess.State()))
				return
			}
			if chunk == nil {
				if !h.resyncOutput(conn, sess, updates, sessionID) {
					return
				}
				continue
			}
			if len(chunk) == 0 {
				continue
			}
			chunk, active := coalesceOutput(chunk, updates, stop)
			if !active {
				return
			}
			resync := chunk == nil
			if resync {
				if !h.resyncOutput(conn, sess, updates, sessionID) {
					return
				}
			} else if !h.writeTerminalOutput(conn, sess, chunk) {
				return
			}
		}
	}
}

func (h *Handler) initialReplay(
	conn messageWriter, sess session.Session, snapshot []byte, updates <-chan []byte, id string,
) bool {
	if sess.Type() == session.TypeTmux || sess.Type() == session.TypeSSHTmux {
		return h.resyncOutput(conn, sess, updates, id)
	}
	return len(snapshot) == 0 || h.sendSnapshot(conn, sess, snapshot)
}

func (h *Handler) resyncOutput(conn messageWriter, sess session.Session, updates <-chan []byte, id string) bool {
	return h.manager.Replay(id, updates, func(snapshot []byte) bool {
		return h.sendSnapshot(conn, sess, snapshot)
	})
}

func (h *Handler) pipeWebSocketToTerminal(
	conn *websocket.Conn,
	sess session.Session,
	sessionID string,
	controls chan string,
) {
	for {
		msgType, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if msgType == websocket.TextMessage {
			var msg ControlMessage
			if json.Unmarshal(data, &msg) == nil &&
				(msg.Type == controlMessageTypePause || msg.Type == controlMessageTypeResume) {
				// Coalesce delivery state without ever waiting behind a blocked writer.
				select {
				case <-controls:
				default:
				}
				controls <- msg.Type
				continue
			}
		}
		h.handleWebSocketMessage(conn, sess, sessionID, msgType, data)
	}
}

func (h *Handler) handleWebSocketMessage(
	conn *websocket.Conn,
	sess session.Session,
	sessionID string,
	msgType int,
	data []byte,
) {
	switch msgType {
	case websocket.BinaryMessage:
		// Discard silently if the session is already gone.
		if sess.State() == session.StateExited {
			return
		}
		start := time.Now()
		written, err := sess.Write(data)
		if h.diagnostics != nil {
			h.diagnostics.RecordTraffic(sessionDiagnosticsHost(sess), ports.DiagnosticTerminalInput, written, time.Since(start))
		}
		if err != nil {
			//nolint:gosec // G706: sessionID is a config-defined identifier
			log.Printf("session %s write error: %v", sessionID, err)
		}

	case websocket.TextMessage:
		var msg ControlMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			log.Printf("invalid control message: %v", err)
			return
		}
		h.handleControl(conn, sess, msg)
	}
}

const terminalPipeGrace = 2 * time.Second

func waitForTerminalPipe(done <-chan struct{}) {
	select {
	case <-done:
	case <-time.After(terminalPipeGrace):
	}
}

func (h *Handler) handleControl(conn *websocket.Conn, sess session.Session, msg ControlMessage) {
	switch msg.Type {
	case controlMessageTypeResize:
		if msg.Cols > 0 && msg.Rows > 0 {
			if err := sess.Resize(msg.Cols, msg.Rows); err != nil {
				log.Printf("resize error: %v", err)
			}
		}
	}
}

func (h *Handler) sendStatus(conn messageWriter, state string) {
	_ = writeControlMessage(conn, ControlMessage{Type: "status", State: state})
}

func (h *Handler) sendSnapshot(conn messageWriter, sess session.Session, snapshot []byte) bool {
	return h.sendReplay(conn, "start") &&
		h.writeTerminalOutput(conn, sess, snapshot) && h.sendReplay(conn, "end")
}

func (h *Handler) sendReplay(conn messageWriter, state string) bool {
	return writeControlMessage(conn, ControlMessage{Type: controlMessageTypeReplay, State: state, Reset: state == "start"})
}

func writeControlMessage(conn messageWriter, msg ControlMessage) bool {
	data, _ := json.Marshal(msg)
	return writeMessage(conn, websocket.TextMessage, data)
}

// writeTerminalOutput writes one terminal-output frame and records the time
// its synchronous websocket write was blocked. Control frames are not terminal
// output and are not counted.
func (h *Handler) writeTerminalOutput(conn messageWriter, sess session.Session, data []byte) bool {
	start := time.Now()
	ok := writeMessage(conn, websocket.BinaryMessage, data)
	if h.diagnostics != nil {
		bytes := 0
		if ok {
			bytes = len(data)
		}
		h.diagnostics.RecordTraffic(sessionDiagnosticsHost(sess), ports.DiagnosticTerminalOutput, bytes, time.Since(start))
	}
	return ok
}

func sessionDiagnosticsHost(sess session.Session) string {
	if named, ok := sess.(session.SSHConnNamer); ok {
		return named.ConnectionName()
	}
	return ""
}

func writeMessage(conn messageWriter, kind int, data []byte) bool {
	return conn.SetWriteDeadline(time.Now().Add(terminalWriteTimeout)) == nil && conn.WriteMessage(kind, data) == nil
}

// Coalescing is bounded in both time and size, independent of the input reader.
func coalesceOutput(chunk []byte, updates <-chan []byte, stop <-chan struct{}) ([]byte, bool) {
	timer := time.NewTimer(terminalCoalesceDelay)
	defer timer.Stop()
	for len(chunk) < terminalFrameBytes {
		select {
		case <-stop:
			return nil, false
		case next, open := <-updates:
			if !open {
				return chunk, true
			}
			if next == nil {
				return nil, true
			}
			chunk = append(chunk, next...)
		case <-timer.C:
			return chunk, true
		}
	}
	return chunk, true
}

// tokenProtocolHeader echoes the Sec-WebSocket-Protocol a browser offered.
// A browser sends the token there because it cannot set Authorization on an
// upgrade; internal/server's authentication has already checked it before
// this handler runs. A browser fails the handshake unless an offered
// subprotocol is echoed.
func tokenProtocolHeader(r *http.Request) http.Header {
	p := r.Header.Get("Sec-WebSocket-Protocol")
	if p == "" {
		return nil
	}
	h := http.Header{}
	h.Set("Sec-WebSocket-Protocol", p)
	return h
}
