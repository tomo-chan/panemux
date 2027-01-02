package ws

import (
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

func TestTerminalOutputDiagnosticsCountBinaryFramesNotControlFrames(t *testing.T) {
	recorder := &recordingDiagnostics{}
	mgr := session.NewManager()
	sess := newWsMock("local")
	updates := make(chan []byte, 1)
	updates <- []byte("output")
	close(updates)
	conn := newRecordingConn()

	NewHandler(mgr, recorder).forwardTerminalOutput(conn, sess, nil, updates, sess.ID(), nil, nil)

	require.Len(t, recorder.traffic, 1)
	got := recorder.traffic[0]
	assert.Equal(t, "", got.host, "the panemux host is empty inside the diagnostics port")
	assert.Equal(t, ports.DiagnosticTerminalOutput, got.kind)
	assert.Equal(t, len("output"), got.bytes)
	assert.Greater(t, len(conn.writes), 1, "control frames still use the websocket")
}
