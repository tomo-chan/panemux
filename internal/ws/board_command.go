package ws

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/gorilla/websocket"

	"panemux/internal/commandcenter"
	"panemux/internal/requestsecurity"
)

var boardCommandUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	CheckOrigin:     checkOrigin,
}

// boardCommandWriteTimeout bounds every WriteMessage call this handler
// makes. Without it, a client that stops reading without closing its TCP
// connection (a sleeping laptop, a dropped network with no FIN) makes
// WriteMessage block indefinitely rather than error — the "keep draining
// without writing" logic in streamBoardCommandEvents only helps once a
// write actually fails, so an un-deadlined write can still wedge the
// Runner's single-query busy flag forever.
const boardCommandWriteTimeout = 10 * time.Second

// boardCommandFrame.Type wire values — see docs/api/agent-board.md's
// GET /ws/board/command section.
const (
	boardCommandFrameTypeLine  = "line"
	boardCommandFrameTypeError = "error"
	boardCommandFrameTypeDone  = "done"
	boardCommandFrameTypeBusy  = "busy"
)

// boardCommandConn is the subset of *websocket.Conn this handler writes
// through, so tests can substitute a fake connection without a real TCP
// socket. *websocket.Conn satisfies this directly.
type boardCommandConn interface {
	WriteMessage(messageType int, data []byte) error
	SetWriteDeadline(t time.Time) error
}

// boardCommandRunner is the subset of *commandcenter.Runner the WS handler
// needs, so tests can substitute a fake query without a real `claude`
// subprocess. *commandcenter.Runner satisfies this directly.
type boardCommandRunner interface {
	Query(ctx context.Context, prompt string) (<-chan commandcenter.Event, error)
}

// boardCommandRequest is the client->server WS frame: one command center
// prompt per message.
type boardCommandRequest struct {
	Prompt string `json:"prompt"`
}

// boardCommandFrame is the server->client WS frame. Type is one of "line",
// "error", "done", or "busy" — see docs/api/agent-board.md's
// GET /ws/board/command section.
//
// Warnings rides whichever terminal frame ends the query — "done" or
// "error" — and is omitted when there is none, so an ordinary turn's frame is
// still the bare {"type":"done"} it has always been. It carries what went
// wrong around the query rather than to it — see commandcenter.Event's own
// doc comment, and #214.
//
//nolint:govet // fieldalignment: Type/Raw/Message/Warnings order kept for readability, padding cost is negligible
type boardCommandFrame struct {
	Type     string          `json:"type"`
	Raw      json.RawMessage `json:"raw,omitempty"`
	Message  string          `json:"message,omitempty"`
	Warnings []string        `json:"warnings,omitempty"`
}

// BoardCommandHandler serves WS /ws/board/command: the command center chat
// used by the Spotlight palette. Like every WebSocket it is reached only
// with the instance token, which internal/server's authentication checks
// before this handler runs (docs/security/auth.md).
type BoardCommandHandler struct {
	runner boardCommandRunner
}

// NewBoardCommandHandler constructs a BoardCommandHandler backed by runner.
func NewBoardCommandHandler(runner boardCommandRunner) *BoardCommandHandler {
	return &BoardCommandHandler{runner: runner}
}

// ServeHTTP handles GET /ws/board/command.
func (h *BoardCommandHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if requestsecurity.Refuse(w, r) {
		return
	}
	conn, err := boardCommandUpgrader.Upgrade(w, r, tokenProtocolHeader(r))
	if err != nil {
		log.Printf("board command ws upgrade error: %v", err)
		return
	}
	defer conn.Close() //nolint:errcheck
	conn.SetReadLimit(wsReadLimitBytes)

	for {
		msgType, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if msgType != websocket.TextMessage {
			continue
		}
		if !h.handlePrompt(r.Context(), conn, data) {
			return
		}
	}
}

// handlePrompt processes one client prompt message. It returns false when
// the underlying connection has failed and the caller should stop reading
// further messages.
func (h *BoardCommandHandler) handlePrompt(ctx context.Context, conn boardCommandConn, data []byte) bool {
	var req boardCommandRequest
	if err := json.Unmarshal(data, &req); err != nil {
		frame := boardCommandFrame{Type: boardCommandFrameTypeError, Message: "invalid request: " + err.Error()}
		return writeBoardCommandFrame(conn, frame)
	}

	events, err := h.runner.Query(ctx, req.Prompt)
	if err != nil {
		if errors.Is(err, commandcenter.ErrBusy) {
			return writeBoardCommandFrame(conn, boardCommandFrame{Type: boardCommandFrameTypeBusy})
		}
		return writeBoardCommandFrame(conn, boardCommandFrame{Type: boardCommandFrameTypeError, Message: err.Error()})
	}
	return streamBoardCommandEvents(conn, events)
}

// streamBoardCommandEvents forwards every event to conn, in order. Once a
// write fails, it keeps ranging over events without writing further — never
// abandoning the channel — so the Runner's own goroutine (and its busy
// flag) is never left blocked sending into a channel nobody drains.
func streamBoardCommandEvents(conn boardCommandConn, events <-chan commandcenter.Event) bool {
	ok := true
	for ev := range events {
		if !ok {
			continue
		}
		if !writeBoardCommandFrame(conn, eventToBoardCommandFrame(ev)) {
			ok = false
		}
	}
	return ok
}

func eventToBoardCommandFrame(ev commandcenter.Event) boardCommandFrame {
	switch ev.Type {
	case commandcenter.EventLine:
		return boardCommandFrame{Type: boardCommandFrameTypeLine, Raw: ev.Raw}
	case commandcenter.EventError:
		return boardCommandFrame{Type: boardCommandFrameTypeError, Message: ev.Err, Warnings: ev.Warnings}
	case commandcenter.EventDone:
		return boardCommandFrame{Type: boardCommandFrameTypeDone, Warnings: ev.Warnings}
	default:
		return boardCommandFrame{Type: boardCommandFrameTypeError, Message: "unknown event type: " + string(ev.Type)}
	}
}

func writeBoardCommandFrame(conn boardCommandConn, frame boardCommandFrame) bool {
	data, err := json.Marshal(frame)
	if err != nil {
		return false
	}
	// A deadline error from the connection itself (e.g. it's already
	// closed) is treated the same as a failed write below — either way the
	// caller must stop writing and fall back to draining only.
	if err := conn.SetWriteDeadline(time.Now().Add(boardCommandWriteTimeout)); err != nil {
		return false
	}
	return conn.WriteMessage(websocket.TextMessage, data) == nil
}
