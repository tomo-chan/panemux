package ws

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"panemux/internal/session"
)

type typedTerminal struct {
	session.Session
	kind session.Type
}

func (s typedTerminal) Type() session.Type { return s.kind }

func TestWS_InitialTmuxReplayUsesManagerSnapshot(t *testing.T) {
	for _, kind := range []session.Type{session.TypeTmux, session.TypeSSHTmux} {
		t.Run(string(kind), func(t *testing.T) {
			mgr := session.NewManager()
			sess := typedTerminal{Session: newWsMock("initial"), kind: kind}
			mgr.Add(sess)
			defer mgr.CloseAll()
			_, updates, off, _ := mgr.Subscribe(sess.ID())
			defer off()
			recorder := newRecordingConn()
			require.True(t, NewHandler(mgr).initialReplay(recorder, sess, []byte("stale"), updates, sess.ID()))
			require.Len(t, recorder.writes, 3)
			require.Empty(t, recorder.writes[1].data, "ignore the stale initial byte snapshot for tmux")
			require.JSONEq(t, `{"type":"replay","state":"start","reset":true}`, string(recorder.writes[0].data))
		})
	}
}

func TestWS_ResyncAndDeliveryFailureBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name       string
		control    string
		chunks     [][]byte
		failAt     int
		writes     int
		registered bool
	}{
		{name: "failed control acknowledgement", control: "pause", failAt: 1},
		{name: "resume missing session", control: "resume", writes: 1},
		{name: "overflow missing session", chunks: [][]byte{nil, []byte("unread")}},
		{name: "overflow snapshot", registered: true, chunks: [][]byte{nil}, writes: 4},
		{name: "coalesced overflow snapshot", registered: true, chunks: [][]byte{[]byte("discard"), nil}, writes: 4},
		{name: "coalesced overflow missing session", chunks: [][]byte{[]byte("discard"), nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr := session.NewManager()
			sess := newWsMock("boundaries")
			if tc.registered {
				endManagedTerminal(t, mgr, sess)
			}
			updates := make(chan []byte, len(tc.chunks))
			for _, chunk := range tc.chunks {
				updates <- chunk
			}
			close(updates)
			var controls chan string
			if tc.control != "" {
				controls = make(chan string, 1)
				controls <- tc.control
				updates = nil
			}
			recorder := newRecordingConn()
			recorder.failAtWrite = tc.failAt
			stop := make(chan struct{})
			done := make(chan struct{})
			go func() {
				defer close(done)
				NewHandler(mgr).forwardTerminalOutput(recorder, sess, nil, updates, sess.ID(), controls, stop)
			}()
			timedOut := false
			select {
			case <-done:
			case <-time.After(time.Second):
				timedOut = true
			}
			close(stop)
			<-done
			require.False(t, timedOut, "delivery failure must terminate forwarding")
			require.Len(t, recorder.writes, tc.writes)
			if tc.writes == 4 {
				require.JSONEq(t, `{"type":"replay","state":"start","reset":true}`, string(recorder.writes[0].data))
				require.JSONEq(t, `{"type":"replay","state":"end"}`, string(recorder.writes[2].data))
			}
			if tc.name == "overflow missing session" {
				require.Len(t, updates, 1)
			}
		})
	}
}

func endManagedTerminal(t *testing.T, mgr *session.Manager, sess *wsMockSession) {
	t.Helper()
	sess.state = session.StateExited
	mgr.Add(sess)
	t.Cleanup(mgr.CloseAll)
	_, ended, off, _ := mgr.Subscribe(sess.ID())
	t.Cleanup(off)
	require.NoError(t, sess.Close())
	select {
	case <-ended:
	case <-time.After(time.Second):
		t.Fatal("session pump did not close")
	}
}

func TestWS_ClosedTerminalReportsExit(t *testing.T) {
	logs := captureWSLog(t)
	sess := newWsMock("ended")
	sess.state = session.StateExited
	updates := make(chan []byte)
	close(updates)
	recorder := newRecordingConn()
	NewHandler(session.NewManager()).forwardTerminalOutput(recorder, sess, nil, updates, sess.ID(), nil, nil)
	require.Len(t, recorder.writes, 1)
	require.JSONEq(t, `{"type":"status","state":"exited"}`, string(recorder.writes[0].data))
	require.Contains(t, logs.String(), "stream closed in state exited")
}

func TestWS_StopInterruptsCoalescing(t *testing.T) {
	stop := make(chan struct{})
	close(stop)
	chunk, active := coalesceOutput([]byte("first"), nil, stop)
	require.False(t, active)
	require.Nil(t, chunk)
	// A pending frame must also be abandoned when shutdown wins the output loop.
	recorder := newRecordingConn()
	updates := make(chan []byte)
	stop = make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		NewHandler(session.NewManager()).forwardTerminalOutput(recorder, newWsMock("stop"), nil, updates, "stop", nil, stop)
	}()
	updates <- []byte("pending")
	close(stop)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not interrupt output")
	}
	require.Empty(t, recorder.writes)
}

func TestWS_DeliveryControlsReplacePendingState(t *testing.T) {
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for _, state := range []string{"pause", "resume"} {
			if conn.WriteJSON(ControlMessage{Type: state}) != nil {
				return
			}
		}
	}))
	defer srv.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+srv.URL[len("http"):], nil)
	require.NoError(t, err)
	defer conn.Close()
	controls := make(chan string, 1)
	NewHandler(session.NewManager()).pipeWebSocketToTerminal(conn, newWsMock("controls"), "controls", controls)
	require.Len(t, controls, 1)
	require.Equal(t, "resume", <-controls)
}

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

func TestWS_QueuedOverflowKeepsKeysAndCtrlCIndependent(t *testing.T) {
	mgr := session.NewManager()
	sess := newWsMock("overflow-input")
	mgr.Add(sess)
	defer mgr.CloseAll()
	srv := setupWSServer(mgr)
	defer srv.Close()
	conn, _, err := websocket.DefaultDialer.Dial(wsURL(srv, sess.ID()), nil)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
	_, _, err = conn.ReadMessage()
	require.NoError(t, err)
	require.NoError(t, conn.WriteJSON(ControlMessage{Type: "pause"}))
	_, data, err := conn.ReadMessage()
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"pause"}`, string(data))
	// More chunks than the 64-entry subscriber queue, while it has no reader.
	for range 200 {
		sess.out <- bytes.Repeat([]byte("x"), 4096)
	}
	sess.out <- []byte("OVERFLOW_COMPLETE")
	require.Eventually(t, func() bool {
		snapshot, _, off, ok := mgr.Subscribe(sess.ID())
		if !ok {
			return false
		}
		off()
		return bytes.HasSuffix(snapshot, []byte("OVERFLOW_COMPLETE"))
	}, time.Second, time.Millisecond)
	for _, key := range []string{"ordinary-key", "\x03"} {
		require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, []byte(key)))
		select {
		case input := <-sess.in:
			require.Equal(t, key, string(input))
		case <-time.After(time.Second):
			t.Fatal("output overflow blocked input")
		}
	}
	require.NoError(t, conn.WriteJSON(ControlMessage{Type: "resume"}))
	for _, expected := range []string{`{"type":"resume"}`, `{"type":"replay","state":"start","reset":true}`} {
		_, data, err = conn.ReadMessage()
		require.NoError(t, err)
		require.JSONEq(t, expected, string(data))
	}
	kind, data, err := conn.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.BinaryMessage, kind)
	require.Len(t, data, 256*1024)
	require.True(t, bytes.HasSuffix(data, []byte("OVERFLOW_COMPLETE")))
	_, data, err = conn.ReadMessage()
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"replay","state":"end"}`, string(data))
}
