package ws

import (
	"bytes"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
	"panemux/internal/session"
)

type trafficRecord struct {
	host    string
	kind    ports.DiagnosticTrafficKind
	bytes   int
	blocked time.Duration
}

type recordingDiagnostics struct {
	traffic []trafficRecord
}

func (r *recordingDiagnostics) RecordTraffic(
	host string, kind ports.DiagnosticTrafficKind, bytes int, blocked time.Duration,
) {
	r.traffic = append(r.traffic, trafficRecord{host: host, kind: kind, bytes: bytes, blocked: blocked})
}
func (r *recordingDiagnostics) RecordCollection(string, time.Duration)              {}
func (r *recordingDiagnostics) RecordPropagation(string, time.Duration)             {}
func (r *recordingDiagnostics) RecordTaskConflict(ports.DiagnosticTaskAction, bool) {}

type sshNamedTerminal struct {
	*wsMockSession
	connection string
}

func (s sshNamedTerminal) ConnectionName() string { return s.connection }

func TestTerminalInputDiagnosticsUseTheSessionsSSHHost(t *testing.T) {
	recorder := &recordingDiagnostics{}
	h := NewHandler(session.NewManager(), recorder)
	sess := sshNamedTerminal{wsMockSession: newWsMock("remote"), connection: "builder"}

	h.handleWebSocketMessage(nil, sess, sess.ID(), websocket.BinaryMessage, []byte("input-bytes"))

	require.Len(t, recorder.traffic, 1)
	got := recorder.traffic[0]
	assert.Equal(t, "builder", got.host)
	assert.Equal(t, ports.DiagnosticTerminalInput, got.kind)
	assert.Equal(t, len("input-bytes"), got.bytes)
	assert.GreaterOrEqual(t, got.blocked, time.Duration(0))
}

func TestTerminalOutputDiagnosticsDoNotCountBrowserFanout(t *testing.T) {
	recorder := &recordingDiagnostics{}
	mgr := session.NewManager()
	sess := newWsMock("local")
	updates := make(chan []byte, 1)
	updates <- []byte("output")
	close(updates)
	conn := newRecordingConn()

	NewHandler(mgr, recorder).forwardTerminalOutput(conn, sess, nil, updates, sess.ID(), nil, nil)

	assert.Empty(t, recorder.traffic, "browser fan-out is not host terminal traffic")
	assert.Greater(t, len(conn.writes), 1, "control frames still use the websocket")
}

func TestTerminalOutputCountsHostBytesWithoutAViewer(t *testing.T) {
	mgr := session.NewManager()
	sess := sshNamedTerminal{wsMockSession: newWsMock("s1"), connection: "builder"}
	payload := []byte("output-from-host")
	mgr.Add(sess)
	defer sess.Close()
	recorder := &recordingDiagnostics{}
	_ = NewHandler(mgr, recorder)
	sess.out <- payload

	require.Eventually(t, func() bool {
		snapshot, _, unsubscribe, ok := mgr.Subscribe("s1")
		if !ok {
			return false
		}
		unsubscribe()
		return bytes.Contains(snapshot, payload)
	}, 2*time.Second, 10*time.Millisecond, "the session pump consumed the host output")

	require.NotEmpty(t, recorder.traffic, "host output crossed the terminal transport before any browser viewer attached")
	assert.Equal(t, "builder", recorder.traffic[0].host)
	assert.Equal(t, len(payload), recorder.traffic[0].bytes)
	assert.Equal(t, ports.DiagnosticBlockedUnmeasured, recorder.traffic[0].blocked)
}
