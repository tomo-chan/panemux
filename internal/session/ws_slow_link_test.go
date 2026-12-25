package session_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"panemux/internal/session"
	"panemux/internal/ws"
)

type wsFrame struct {
	control map[string]any
	data    string
}

func readWSFrame(t *testing.T, conn *websocket.Conn, within time.Duration) wsFrame {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(within)))
	kind, data, err := conn.ReadMessage()
	require.NoError(t, err, "the WebSocket must stay open")
	if kind == websocket.BinaryMessage {
		return wsFrame{data: string(data)}
	}
	var control map[string]any
	require.NoError(t, json.Unmarshal(data, &control))
	return wsFrame{control: control}
}

func waitForWSControl(t *testing.T, conn *websocket.Conn, within time.Duration, controlType string) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		if readWSFrame(t, conn, time.Until(deadline)).control["type"] == controlType {
			return
		}
	}
}

// readReplay reads through a replay's end and returns its binary snapshot.
func readReplay(t *testing.T, conn *websocket.Conn, within time.Duration) string {
	t.Helper()
	var snapshot strings.Builder
	started := false
	for {
		frame := readWSFrame(t, conn, within)
		switch {
		case frame.control["type"] == "replay" && frame.control["state"] == "start":
			started = true
		case frame.control["type"] == "replay" && frame.control["state"] == "end":
			require.True(t, started)
			return snapshot.String()
		case started && frame.control == nil:
			snapshot.WriteString(frame.data)
		}
	}
}

func connectSlowSSHWebSocket(t *testing.T, sshLatency, frameReadLimit time.Duration) (*websocket.Conn, *atomic.Int32) {
	t.Helper()
	socket := fmt.Sprintf("panemux-ws-slow-%d", time.Now().UnixNano())
	tmux := func(args ...string) ([]byte, error) { return session.ReplayTmuxCommand(socket, args...).Output() }
	t.Cleanup(func() { _, _ = tmux("kill-server") })
	_, err := tmux("new-session", "-d", "-s", "replay", "printf WS_SCREEN; cat")
	require.NoError(t, err)
	var latency atomic.Int64
	attachAttempts := &atomic.Int32{}
	client := session.RealTmuxSSHClientWithLatency(t, socket, nil, &latency)
	raw, err := session.NewTmuxSSHAttachFromClient("ws-slow", "slow", "replay", session.SSHConfig{}, client, nil)
	require.NoError(t, err)
	s := session.ObserveTmuxSSHAttachAttemptsForTest(raw, attachAttempts)
	mgr := session.NewManager()
	mgr.Add(s)
	t.Cleanup(mgr.CloseAll)
	_, probe, off, _ := mgr.Subscribe(s.ID())
	var seen strings.Builder
	require.Eventually(t, func() bool {
		select {
		case data := <-probe:
			seen.Write(data)
		default:
		}
		return strings.Contains(seen.String(), "WS_SCREEN")
	}, frameReadLimit, time.Millisecond)
	off()

	router := chi.NewRouter()
	router.Get("/ws/{sessionID}", ws.NewHandler(mgr).ServeHTTP)
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	latency.Store(int64(sshLatency))
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/"+s.ID(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.Equal(t, "connected", readWSFrame(t, conn, frameReadLimit).control["state"])
	require.Contains(t, readReplay(t, conn, frameReadLimit), "WS_SCREEN")
	return conn, attachAttempts
}

// Issue #607 end to end: real tmux behind an SSH link slower than the redraw
// deadline, served through the WebSocket handler. The socket stays open, the
// screen arrives, typed input echoes back, and a later resume does not wait
// for another deadline.
func TestWSOverSlowSSHLinkKeepsTheSocketAndTerminalLive(t *testing.T) {
	session.SkipRealTmuxInShort(t)
	const sshLatency = 2 * time.Second
	redrawTimeout := session.TmuxReplayTimeoutForTest()
	// Frame reads need a hang guard, not a behavioral deadline. Keep that guard
	// outside the combined scale of the redraw deadline and the slow link; the
	// behavioral resume assertion below uses attach causality instead.
	frameReadLimit := 2 * (redrawTimeout + sshLatency)
	frozen := time.Unix(1_000_000, 0)
	restoreReplayNow := session.SetTmuxReplayNowForTest(func() time.Time { return frozen })
	t.Cleanup(restoreReplayNow)
	conn, attachAttempts := connectSlowSSHWebSocket(t, sshLatency, frameReadLimit)

	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, []byte("typed-over-ws\n")))
	var echoed strings.Builder
	for !strings.Contains(echoed.String(), "typed-over-ws") {
		echoed.WriteString(readWSFrame(t, conn, frameReadLimit).data)
	}
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"pause"}`)))
	waitForWSControl(t, conn, frameReadLimit, "pause")

	attachAttemptsBeforeResume := attachAttempts.Load()
	require.Equal(t, int32(1), attachAttemptsBeforeResume,
		"the initial replay must attempt one fresh attach before using recorded output")
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"resume"}`)))
	require.Equal(t, "resume", readWSFrame(t, conn, frameReadLimit).control["type"])
	require.Contains(t, readReplay(t, conn, frameReadLimit), "WS_SCREEN")
	// A replay that waits for a redraw calls newAttach synchronously before it
	// can answer resume. Counting that seam proves the causal property without
	// turning scheduler or coverage-instrumentation time into a behavioral assertion.
	require.Equal(t, attachAttemptsBeforeResume, attachAttempts.Load(),
		"a resume after a failed redraw reuses the recorded output instead of attaching again")

	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, []byte("after-resume\n")))
	var postResume strings.Builder
	for !strings.Contains(postResume.String(), "after-resume") {
		postResume.WriteString(readWSFrame(t, conn, frameReadLimit).data)
	}
}
