package hostagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeBoardWriteExecutor struct { //nolint:govet // fieldalignment: test fake fields are grouped by use
	sendErr error
	rows    []boardWriteHistoryRow
	sends   []boardWriteHistoryRow
	onSend  func()
	mu      sync.Mutex
}

func (f *fakeBoardWriteExecutor) Send(_ context.Context, team, from, to, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, boardWriteHistoryRow{Team: team, From: from, To: to, Body: body})
	if f.onSend != nil {
		f.onSend()
	}
	return f.sendErr
}

func (f *fakeBoardWriteExecutor) Messages(
	_ context.Context, team, beforeID string, limit int,
) ([]boardWriteHistoryRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rows := append([]boardWriteHistoryRow(nil), f.rows...)
	end := len(rows)
	if beforeID != "" {
		anchor := -1
		for i, row := range rows {
			if row.ID == beforeID {
				anchor = i
			}
		}
		if anchor < 0 {
			return nil, fmt.Errorf("missing fake before id %q", beforeID)
		}
		end = anchor
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	return append([]boardWriteHistoryRow(nil), rows[start:end]...), nil
}

func (f *fakeBoardWriteExecutor) sendCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sends)
}

func validBoardWriteRequest() WriteRequest {
	return WriteRequest{
		ID:   WriteID{SourceEndpoint: "endpoint-a", Team: "panemux", RowID: "row-1"},
		Team: "panemux", From: "worker@local", To: "orch", Body: "payload",
	}
}

func TestProtocolWriteRoundTrip(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	got := make(chan WriteRequest, 1)
	server := NewServer(ServerOptions{
		Collect: observeLocal(newObservationTestService(func(context.Context, string) ([]byte, error) {
			return nil, context.DeadlineExceeded
		}, nil)),
		Write: func(_ context.Context, write WriteRequest) error {
			got <- write
			return nil
		},
	})
	done := make(chan error, 1)
	go func() { done <- server.Serve(context.Background(), listener) }()
	conn, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	dec, enc := json.NewDecoder(conn), json.NewEncoder(conn)
	var msg Message
	require.NoError(t, dec.Decode(&msg))
	require.Equal(t, 3, msg.Protocol)

	write := validBoardWriteRequest()
	require.NoError(t, enc.Encode(Request{Op: opWrite, ID: 7, Write: &write}))
	require.NoError(t, dec.Decode(&msg))
	assert.Equal(t, opWriteResult, msg.Op)
	assert.Equal(t, uint64(7), msg.ID)
	assert.Empty(t, msg.Error)
	select {
	case gotWrite := <-got:
		assert.Equal(t, write, gotWrite)
	case <-time.After(time.Second):
		t.Fatal("write request did not reach the server write handler")
	}
	require.NoError(t, conn.Close())
	require.NoError(t, listener.Close())
	<-done
}

func TestBoardWriteValidationRunsBeforeExecution(t *testing.T) {
	for _, test := range []struct { //nolint:govet // fieldalignment: table fields are grouped by use
		name   string
		mutate func(*WriteRequest)
	}{
		{name: "source endpoint empty", mutate: func(w *WriteRequest) { w.ID.SourceEndpoint = "" }},
		{name: "source endpoint control", mutate: func(w *WriteRequest) { w.ID.SourceEndpoint = "bad\nendpoint" }},
		{name: "row id empty", mutate: func(w *WriteRequest) { w.ID.RowID = "" }},
		{name: "row id control", mutate: func(w *WriteRequest) { w.ID.RowID = "row\x00" }},
		{name: "id team mismatch", mutate: func(w *WriteRequest) { w.ID.Team = "other" }},
		{name: "team invalid", mutate: func(w *WriteRequest) { w.Team = "bad/team" }},
		{name: "from invalid", mutate: func(w *WriteRequest) { w.From = "bad from" }},
		{name: "to invalid", mutate: func(w *WriteRequest) { w.To = "bad/to" }},
		{name: "body NUL", mutate: func(w *WriteRequest) { w.Body = "bad\x00body" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			executor := &fakeBoardWriteExecutor{}
			store, err := newBoardWriteStore(filepath.Join(t.TempDir(), "writes.json"), executor)
			require.NoError(t, err)
			write := validBoardWriteRequest()
			test.mutate(&write)
			require.Error(t, store.Write(context.Background(), write))
			assert.Zero(t, executor.sendCount(), "invalid input must be rejected before send.sh can run")
		})
	}
}

func TestBoardWriteSuppressesDuplicateAcrossRestartAndKeepsOnlyHeadRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "writes.json")
	executor := &fakeBoardWriteExecutor{}
	store, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)
	write := validBoardWriteRequest()

	require.NoError(t, store.Write(context.Background(), write))
	require.NoError(t, store.Write(context.Background(), write))
	assert.Equal(t, 1, executor.sendCount(), "a repeated source row ID is an acknowledged duplicate")

	restarted, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)
	require.NoError(t, restarted.Write(context.Background(), write))
	assert.Equal(t, 1, executor.sendCount(), "the written record must survive an agent restart")

	next := write
	next.ID.RowID = "row-2"
	next.Body = "next"
	require.NoError(t, restarted.Write(context.Background(), next))
	assert.Equal(t, 2, executor.sendCount())
	persisted, err := loadBoardWriteState(path)
	require.NoError(t, err)
	source := persisted.Sources["endpoint-a"]["panemux"]
	require.NotNil(t, source.Written)
	assert.Equal(t, "row-2", source.Written.RowID,
		"the relay persists its receive position before the next row, so only the newest written row is retained")
	assert.Nil(t, source.Intent)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
}

func TestBoardWriteRecordsIntentBeforeInvokingAgmsg(t *testing.T) {
	path := filepath.Join(t.TempDir(), "writes.json")
	write := validBoardWriteRequest()
	executor := &fakeBoardWriteExecutor{}
	executor.onSend = func() {
		persisted, err := loadBoardWriteState(path)
		require.NoError(t, err)
		source := persisted.Sources["endpoint-a"]["panemux"]
		require.NotNil(t, source.Intent, "the intent must be durable before send.sh can commit")
		assert.Equal(t, write.ID.RowID, source.Intent.RowID)
		assert.Equal(t, write.Body, source.Intent.Body)
	}
	store, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)
	require.NoError(t, store.Write(context.Background(), write))
}

func TestBoardWriteCrashAfterWriteVerifiesBeforeRetrying(t *testing.T) {
	for _, test := range []struct {
		name          string
		committed     bool
		wantSendCalls int
	}{
		{name: "write reached agmsg", committed: true, wantSendCalls: 1},
		{name: "write did not reach agmsg", committed: false, wantSendCalls: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "writes.json")
			write := validBoardWriteRequest()
			executor := &fakeBoardWriteExecutor{
				rows:    []boardWriteHistoryRow{{ID: "baseline", Team: "panemux", From: "someone", To: "orch", Body: "before"}},
				sendErr: errors.New("response lost after remote write"),
			}
			store, err := newBoardWriteStore(path, executor)
			require.NoError(t, err)
			require.Error(t, store.Write(context.Background(), write))
			require.Equal(t, 1, executor.sendCount())

			if test.committed {
				executor.rows = append(executor.rows, boardWriteHistoryRow{
					ID: "written", Team: write.Team, From: write.From, To: write.To, Body: write.Body,
				})
			}
			restarted, err := newBoardWriteStore(path, executor)
			require.NoError(t, err)
			executor.sendErr = nil
			require.NoError(t, restarted.Write(context.Background(), write))
			assert.Equal(t, test.wantSendCalls, executor.sendCount())
			persisted, err := loadBoardWriteState(path)
			require.NoError(t, err)
			source := persisted.Sources["endpoint-a"]["panemux"]
			require.NotNil(t, source.Written)
			assert.Nil(t, source.Intent)
		})
	}
}

func TestBoardWriteCrashVerificationPaginatesBackToBaseline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "writes.json")
	write := validBoardWriteRequest()
	executor := &fakeBoardWriteExecutor{
		rows:    []boardWriteHistoryRow{{ID: "baseline", Team: "panemux", From: "someone", To: "orch", Body: "before"}},
		sendErr: errors.New("response lost"),
	}
	store, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)
	require.Error(t, store.Write(context.Background(), write))
	require.Equal(t, 1, executor.sendCount())

	for i := 1; i <= 260; i++ {
		executor.rows = append(executor.rows, boardWriteHistoryRow{
			ID: fmt.Sprintf("row-%03d", i), Team: "panemux", From: "someone", To: "orch", Body: "noise",
		})
	}
	executor.rows = append(executor.rows, boardWriteHistoryRow{
		ID: "written", Team: write.Team, From: write.From, To: write.To, Body: write.Body,
	})
	restarted, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)
	require.NoError(t, restarted.Write(context.Background(), write))
	assert.Equal(t, 1, executor.sendCount(),
		"verification must scan older pages instead of missing the write outside one newest window")
}

func TestBoardWriteRequestsAreSerialized(t *testing.T) {
	path := filepath.Join(t.TempDir(), "writes.json")
	started := make(chan struct{})
	release := make(chan struct{})
	executor := &fakeBoardWriteExecutor{}
	executor.onSend = func() {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
	}
	store, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)
	write := validBoardWriteRequest()
	done := make(chan error, 1)
	go func() { done <- store.Write(context.Background(), write) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first write did not start")
	}
	secondDone := make(chan error, 1)
	go func() { secondDone <- store.Write(context.Background(), write) }()
	select {
	case err := <-secondDone:
		t.Fatalf("second write finished while the first was still inside send.sh: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	require.NoError(t, <-done)
	require.NoError(t, <-secondDone)
	assert.Equal(t, 1, executor.sendCount())
}

func TestBoardWriteRejectsOutOfOrderRowWhileIntentIsUnresolved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "writes.json")
	executor := &fakeBoardWriteExecutor{sendErr: errors.New("response lost")}
	store, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)
	write := validBoardWriteRequest()
	require.Error(t, store.Write(context.Background(), write))
	next := write
	next.ID.RowID = "row-2"
	err = store.Write(context.Background(), next)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "out of order")
	assert.Equal(t, 1, executor.sendCount(), "an unresolved head intent must not be displaced by a later row")
}

func TestBoardWriteRejectsOversizedOpaqueValues(t *testing.T) {
	executor := &fakeBoardWriteExecutor{}
	store, err := newBoardWriteStore(filepath.Join(t.TempDir(), "writes.json"), executor)
	require.NoError(t, err)
	write := validBoardWriteRequest()
	write.ID.RowID = strings.Repeat("x", maxBoardWriteOpaqueLength+1)
	require.Error(t, store.Write(context.Background(), write))
	assert.Zero(t, executor.sendCount())
}
