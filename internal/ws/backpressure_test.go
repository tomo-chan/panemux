package ws

import (
	"bytes"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"panemux/internal/session"
)

func TestWS_PauseResumeReplaysWithoutSocketChurn(t *testing.T) {
	mgr := session.NewManager()
	sess := newWsMock("delivery")
	mgr.Add(sess)
	defer mgr.CloseAll()
	srv := setupWSServer(mgr)
	defer srv.Close()
	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv, sess.ID()), nil)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, _, err = conn.ReadMessage()
	require.NoError(t, err)
	require.NoError(t, conn.WriteJSON(ControlMessage{Type: "pause"}))
	_, data, err := conn.ReadMessage()
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"pause"}`, string(data))
	sess.out <- []byte("hidden\x1b[31moutput\x1b[0m")
	require.Eventually(t, func() bool {
		snapshot, _, off, ok := mgr.Subscribe(sess.ID())
		if !ok {
			return false
		}
		off()
		return bytes.Contains(snapshot, []byte("hidden"))
	}, time.Second, time.Millisecond)
	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, []byte("\x03")))
	select {
	case input := <-sess.in:
		require.Equal(t, []byte("\x03"), input)
	case <-time.After(time.Second):
		t.Fatal("paused output blocked Ctrl-C")
	}
	require.NoError(t, conn.WriteJSON(ControlMessage{Type: "resume"}))
	_, data, err = conn.ReadMessage()
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"resume"}`, string(data))
	_, data, err = conn.ReadMessage()
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"replay","state":"start","reset":true}`, string(data))
	kind, data, err := conn.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.BinaryMessage, kind)
	require.Equal(t, "hidden\x1b[31moutput\x1b[0m", string(data))
	_, data, err = conn.ReadMessage()
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"replay","state":"end"}`, string(data))
}

func TestWS_OutputCoalescesWithWriteDeadlines(t *testing.T) {
	recorder := newRecordingConn()
	updates := make(chan []byte, 4)
	for _, s := range []string{"\x1b[", "31m", "hello", "\x1b[0m"} {
		updates <- []byte(s)
	}
	close(updates)
	before := time.Now()
	NewHandler(session.NewManager()).forwardTerminalOutput(
		recorder, newWsMock("coalesce"), nil, updates, "coalesce", nil, nil,
	)
	require.Len(t, recorder.writes, 2)
	require.Equal(t, []byte("\x1b[31mhello\x1b[0m"), recorder.writes[0].data)
	require.Equal(t, websocket.BinaryMessage, recorder.writes[0].messageType)
	require.Len(t, recorder.deadlines, 2)
	for _, deadline := range recorder.deadlines {
		require.True(t, deadline.After(before))
		require.True(t, deadline.Before(time.Now().Add(6*time.Second)))
	}
}
