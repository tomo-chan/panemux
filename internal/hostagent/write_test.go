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
	"panemux/internal/cachedir"
	"panemux/internal/fileops"
	"panemux/internal/homedir"
)

type fakeBoardWriteExecutor struct { //nolint:govet // fieldalignment: test fake fields are grouped by use
	sendErr     error
	messagesErr error
	rows        []boardWriteHistoryRow
	sends       []boardWriteHistoryRow
	beforeIDs   []string
	onSend      func()
	mu          sync.Mutex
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
	if f.messagesErr != nil {
		return nil, f.messagesErr
	}
	f.beforeIDs = append(f.beforeIDs, beforeID)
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
		{name: "body empty", mutate: func(w *WriteRequest) { w.Body = "" }},
		{name: "body only trailing newlines", mutate: func(w *WriteRequest) { w.Body = "\n\n" }},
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

func TestBoardWriteTrailingNewlinesUseCanonicalBodyAcrossRetry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "writes.json")
	write := validBoardWriteRequest()
	write.Body = "payload\n\n"
	executor := &fakeBoardWriteExecutor{sendErr: errors.New("response lost after remote write")}
	store, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)

	require.Error(t, store.Write(context.Background(), write))
	require.Equal(t, 1, executor.sendCount())
	executor.mu.Lock()
	sends := append([]boardWriteHistoryRow(nil), executor.sends...)
	executor.mu.Unlock()
	require.Len(t, sends, 1)
	assert.Equal(t, "payload", sends[0].Body, "send.sh must receive the canonical body")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var persisted boardWriteState
	require.NoError(t, json.Unmarshal(data, &persisted),
		"inspect the durable bytes directly: loadBoardWriteState intentionally canonicalizes legacy state")
	source := persisted.Sources["endpoint-a"]["panemux"]
	require.NotNil(t, source.Intent)
	assert.Equal(t, "payload", source.Intent.Body,
		"the durable intent must use the body form agmsg stores, not the pre-normalization input")

	executor.rows = append(executor.rows, boardWriteHistoryRow{
		ID: "written", Team: write.Team, From: write.From, To: write.To, Body: "payload",
	})
	executor.sendErr = nil
	restarted, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)
	require.NoError(t, restarted.Write(context.Background(), write))
	assert.Equal(t, 1, executor.sendCount(),
		"the canonical stored row must acknowledge the retried write instead of duplicating it")
}

func TestBoardWriteStateLoadCanonicalizesLegacyBodies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "writes.json")
	legacy := `{"sources":{"endpoint-a":{"panemux":{` +
		`"written":{"row_id":"row-1","team":"panemux","from":"worker@local","to":"orch","body":"payload\n\n"},` +
		`"intent":{"row_id":"row-2","team":"panemux","from":"worker@local","to":"orch",` +
		`"body":"pending\n","baseline_id":"baseline"}}}}}`
	require.NoError(t, os.WriteFile(path, []byte(legacy), 0600))

	state, err := loadBoardWriteState(path)
	require.NoError(t, err)
	source := state.Sources["endpoint-a"]["panemux"]
	require.NotNil(t, source.Written)
	require.NotNil(t, source.Intent)
	assert.Equal(t, "payload", source.Written.Body)
	assert.Equal(t, "pending", source.Intent.Body)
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

func TestBoardWriteStateSurvivesRuntimeDirectoryReplacement(t *testing.T) {
	runtimeDir := t.TempDir()
	home := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	t.Setenv("XDG_STATE_HOME", "")
	homedir.SetForTest(t, home)
	path, err := boardWriteStatePath()
	require.NoError(t, err)

	write := validBoardWriteRequest()
	executor := &fakeBoardWriteExecutor{sendErr: errors.New("response lost after commit")}
	store, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)
	require.Error(t, store.Write(context.Background(), write))
	require.Equal(t, 1, executor.sendCount())
	executor.rows = append(executor.rows, boardWriteHistoryRow{
		ID: "committed", Team: write.Team, From: write.From, To: write.To, Body: write.Body,
	})
	executor.sendErr = nil

	require.NoError(t, os.RemoveAll(runtimeDir), "synthetic runtime state is disposable test data")
	restartedPath, err := boardWriteStatePath()
	require.NoError(t, err)
	restarted, err := newBoardWriteStore(restartedPath, executor)
	require.NoError(t, err)
	require.NoError(t, restarted.Write(context.Background(), write))
	assert.Equal(t, 1, executor.sendCount(),
		"losing the runtime directory must not lose the durable write-intent record")
	assert.Equal(t, filepath.Join(home, ".local", "state", "panemux", "agent", "board-writes.json"), restartedPath)
}

func TestBoardWriteStateSurvivesCacheDirectoryReplacement(t *testing.T) {
	cacheDir := t.TempDir()
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	cachedir.SetForTest(t, cacheDir)
	homedir.SetForTest(t, home)
	path, err := boardWriteStatePath()
	require.NoError(t, err)

	write := validBoardWriteRequest()
	executor := &fakeBoardWriteExecutor{sendErr: errors.New("response lost after commit")}
	store, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)
	require.Error(t, store.Write(context.Background(), write))
	require.Equal(t, 1, executor.sendCount())
	executor.rows = append(executor.rows, boardWriteHistoryRow{
		ID: "committed", Team: write.Team, From: write.From, To: write.To, Body: write.Body,
	})
	executor.sendErr = nil

	require.NoError(t, os.RemoveAll(cacheDir), "synthetic cache state is disposable test data")
	restarted, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)
	require.NoError(t, restarted.Write(context.Background(), write))
	assert.Equal(t, 1, executor.sendCount(),
		"deleting the user cache must not lose the durable write-intent record")
}

func TestBoardWriteStatePathUsesXDGStateHome(t *testing.T) {
	home := t.TempDir()
	stateHome := t.TempDir()
	homedir.SetForTest(t, home)
	t.Setenv("XDG_STATE_HOME", stateHome)

	path, err := boardWriteStatePath()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(stateHome, "panemux", "agent", "board-writes.json"), path)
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

	executor.rows = append(executor.rows, boardWriteHistoryRow{
		ID: "written", Team: write.Team, From: write.From, To: write.To, Body: write.Body,
	})
	for i := 1; i <= 260; i++ {
		executor.rows = append(executor.rows, boardWriteHistoryRow{
			ID: fmt.Sprintf("row-%03d", i), Team: "panemux", From: "someone", To: "orch", Body: "noise",
		})
	}
	restarted, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)
	require.NoError(t, restarted.Write(context.Background(), write))
	assert.Equal(t, 1, executor.sendCount(),
		"verification must scan older pages instead of missing the write outside one newest window")
	require.Equal(t, []string{"", "", "row-061"}, executor.beforeIDs,
		"the second verification page must be anchored on the oldest row of the newest page")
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

func TestBoardWriteStateLoadFailures(t *testing.T) {
	dir := t.TempDir()
	_, err := loadBoardWriteState(dir)
	require.ErrorContains(t, err, "read board write state")

	corrupt := filepath.Join(dir, "corrupt.json")
	require.NoError(t, os.WriteFile(corrupt, []byte("{"), 0600))
	_, err = loadBoardWriteState(corrupt)
	require.ErrorContains(t, err, "parse board write state")
	_, err = newBoardWriteStore(corrupt, &fakeBoardWriteExecutor{})
	require.ErrorContains(t, err, "parse board write state")

	nullSources := filepath.Join(dir, "null-sources.json")
	require.NoError(t, os.WriteFile(nullSources, []byte(`{"sources":null}`), 0600))
	state, err := loadBoardWriteState(nullSources)
	require.NoError(t, err)
	require.NotNil(t, state.Sources)

	nullSource := filepath.Join(dir, "null-source.json")
	require.NoError(t, os.WriteFile(nullSource, []byte(`{"sources":{"endpoint-a":{"panemux":null}}}`), 0600))
	state, err = loadBoardWriteState(nullSource)
	require.NoError(t, err)
	require.Contains(t, state.Sources["endpoint-a"], "panemux")
}

func TestBoardWriteBaselineReadFailure(t *testing.T) {
	executor := &fakeBoardWriteExecutor{messagesErr: errors.New("history unavailable")}
	store, err := newBoardWriteStore(filepath.Join(t.TempDir(), "writes.json"), executor)
	require.NoError(t, err)
	err = store.Write(context.Background(), validBoardWriteRequest())
	require.ErrorContains(t, err, "read board write baseline")
	assert.Zero(t, executor.sendCount())
}

func TestBoardWriteIntentPersistenceFailure(t *testing.T) {
	fileops.SetOpsForTest(t, (&fileops.Spy{WriteErr: errors.New("disk full")}).Ops())
	executor := &fakeBoardWriteExecutor{}
	store, err := newBoardWriteStore(filepath.Join(t.TempDir(), "writes.json"), executor)
	require.NoError(t, err)
	err = store.Write(context.Background(), validBoardWriteRequest())
	require.ErrorContains(t, err, "record board write intent")
	assert.Zero(t, executor.sendCount(), "an intent that never reached disk must not be sent")
}

func unresolvedBoardWriteStore(t *testing.T, executor *fakeBoardWriteExecutor) (*boardWriteStore, WriteRequest) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "writes.json")
	originalSendErr := executor.sendErr
	executor.sendErr = errors.New("response lost")
	store, err := newBoardWriteStore(path, executor)
	require.NoError(t, err)
	write := validBoardWriteRequest()
	require.Error(t, store.Write(context.Background(), write))
	require.Equal(t, 1, executor.sendCount())
	executor.sendErr = originalSendErr
	return store, write
}

func boardWriteNoiseRows(count int, firstID string) []boardWriteHistoryRow {
	rows := make([]boardWriteHistoryRow, 0, count)
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("noise-%03d", i)
		if i == 0 && firstID != "generated" {
			id = firstID
		}
		rows = append(rows, boardWriteHistoryRow{
			ID: id, Team: "panemux", From: "someone", To: "orch", Body: "noise",
		})
	}
	return rows
}

func TestBoardWriteCompletionPersistenceFailureRestoresIntent(t *testing.T) {
	spy := &fileops.Spy{}
	fileops.SetOpsForTest(t, spy.Ops())
	executor := &fakeBoardWriteExecutor{}
	executor.onSend = func() { spy.WriteErr = errors.New("disk full") }
	store, err := newBoardWriteStore(filepath.Join(t.TempDir(), "writes.json"), executor)
	require.NoError(t, err)
	err = store.Write(context.Background(), validBoardWriteRequest())
	require.ErrorContains(t, err, "record completed board write")
	store.mu.Lock()
	source := store.state.Sources["endpoint-a"]["panemux"]
	require.NotNil(t, source.Intent)
	assert.Nil(t, source.Written, "a completion that never reached disk must leave the intent unresolved")
	store.mu.Unlock()
}

func TestBoardWriteVerificationFailureBranches(t *testing.T) {
	t.Run("history read", func(t *testing.T) {
		executor := &fakeBoardWriteExecutor{rows: []boardWriteHistoryRow{{ID: "baseline", Team: "panemux"}}}
		store, write := unresolvedBoardWriteStore(t, executor)
		executor.messagesErr = errors.New("history unavailable")
		err := store.Write(context.Background(), write)
		require.ErrorContains(t, err, "read board write history for verification")
	})

	t.Run("retry send failure", func(t *testing.T) {
		executor := &fakeBoardWriteExecutor{rows: []boardWriteHistoryRow{{ID: "baseline", Team: "panemux"}}}
		store, write := unresolvedBoardWriteStore(t, executor)
		executor.sendErr = errors.New("send still failing")
		err := store.Write(context.Background(), write)
		require.ErrorContains(t, err, "send board write through agmsg")
		assert.Equal(t, 2, executor.sendCount())
	})

	t.Run("empty history without baseline is not written", func(t *testing.T) {
		executor := &fakeBoardWriteExecutor{}
		store, write := unresolvedBoardWriteStore(t, executor)
		require.NoError(t, store.Write(context.Background(), write))
		assert.Equal(t, 2, executor.sendCount(), "the unresolved write is absent and must be retried")
	})

	t.Run("baseline absent from partial history", func(t *testing.T) {
		executor := &fakeBoardWriteExecutor{rows: []boardWriteHistoryRow{{ID: "baseline", Team: "panemux"}}}
		store, write := unresolvedBoardWriteStore(t, executor)
		executor.rows = boardWriteNoiseRows(3, "generated")
		err := store.Write(context.Background(), write)
		require.ErrorContains(t, err, "baseline is absent")
	})

	t.Run("partial history without baseline is not written", func(t *testing.T) {
		executor := &fakeBoardWriteExecutor{}
		store, write := unresolvedBoardWriteStore(t, executor)
		executor.rows = boardWriteNoiseRows(3, "generated")
		require.NoError(t, store.Write(context.Background(), write))
		assert.Equal(t, 2, executor.sendCount(), "with no baseline the whole history is available to scan")
	})

	t.Run("baseline absent before an empty older page", func(t *testing.T) {
		executor := &fakeBoardWriteExecutor{rows: []boardWriteHistoryRow{{ID: "baseline", Team: "panemux"}}}
		store, write := unresolvedBoardWriteStore(t, executor)
		executor.rows = boardWriteNoiseRows(boardWritePageSize, "generated")
		err := store.Write(context.Background(), write)
		require.ErrorContains(t, err, "baseline is absent")
	})

	t.Run("pagination must make backward progress", func(t *testing.T) {
		executor := &fakeBoardWriteExecutor{rows: []boardWriteHistoryRow{{ID: "baseline", Team: "panemux"}}}
		store, write := unresolvedBoardWriteStore(t, executor)
		executor.rows = boardWriteNoiseRows(boardWritePageSize, "")
		err := store.Write(context.Background(), write)
		require.ErrorContains(t, err, "pagination made no backward progress")
	})
}

func installBoardWriteAgmsgFixture(t *testing.T, scripts map[string]string) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".agents", "skills", "agmsg", "scripts")
	require.NoError(t, os.MkdirAll(dir, 0700))
	for name, body := range scripts {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(body), 0600))
		require.NoError(t, os.Chmod(path, 0700))
	}
	homedir.SetForTest(t, home)
	t.Setenv("HOME", home)
}

func TestLocalBoardWriteExecutorSendValidationAndResults(t *testing.T) {
	capture := filepath.Join(t.TempDir(), "captured-body")
	t.Setenv("PANEMUX_TEST_CAPTURE", capture)
	installBoardWriteAgmsgFixture(t, map[string]string{
		"send.sh": "#!/bin/sh\ncat > \"$PANEMUX_TEST_CAPTURE\"\n",
	})
	executor := localBoardWriteExecutor{home: boardWriteHome}
	require.Error(t, executor.Send(context.Background(), "bad/team", "worker", "orch", "payload"))
	require.Error(t, executor.Send(context.Background(), "panemux", "worker", "orch", "bad\x00body"))
	require.Error(t, executor.Send(context.Background(), "panemux", "worker", "orch", ""))
	require.Error(t, executor.Send(context.Background(), "panemux", "worker", "orch", "\n\n"))
	assert.NoFileExists(t, capture, "invalid input must never execute even the synthetic send.sh")

	require.NoError(t, executor.Send(context.Background(), "panemux", "worker", "orch", "payload"))
	body, err := os.ReadFile(capture)
	require.NoError(t, err)
	assert.Equal(t, "payload", string(body))

	installBoardWriteAgmsgFixture(t, map[string]string{
		"send.sh": "#!/bin/sh\necho send problem >&2\nexit 7\n",
	})
	err = executor.Send(context.Background(), "panemux", "worker", "orch", "payload")
	require.ErrorContains(t, err, "send problem")
}

func TestLocalBoardWriteExecutorHomeFailures(t *testing.T) {
	t.Run("home unavailable", func(t *testing.T) {
		homedir.SetFailingForTest(t, errors.New("no home"))
		executor := localBoardWriteExecutor{home: boardWriteHome}
		require.ErrorContains(t, executor.Send(context.Background(), "panemux", "worker", "orch", "payload"),
			"agent agmsg home directory")
	})

	t.Run("messages home unavailable", func(t *testing.T) {
		homedir.SetFailingForTest(t, errors.New("no home"))
		executor := localBoardWriteExecutor{home: boardWriteHome}
		_, err := executor.Messages(context.Background(), "panemux", "", 10)
		require.ErrorContains(t, err, "agent agmsg home directory")
	})

	t.Run("home relative", func(t *testing.T) {
		homedir.SetForTest(t, "relative-home")
		executor := localBoardWriteExecutor{home: boardWriteHome}
		require.ErrorContains(t, executor.Send(context.Background(), "panemux", "worker", "orch", "payload"),
			"absolute")
	})
}

func TestLocalBoardWriteExecutorUsesTheHomeDirectorySeam(t *testing.T) {
	capture := filepath.Join(t.TempDir(), "captured-body")
	t.Setenv("PANEMUX_TEST_CAPTURE", capture)
	installBoardWriteAgmsgFixture(t, map[string]string{
		"send.sh": "#!/bin/sh\ncat > \"$PANEMUX_TEST_CAPTURE\"\n",
	})
	t.Setenv("HOME", t.TempDir())

	executor := localBoardWriteExecutor{home: boardWriteHome}
	require.NoError(t, executor.Send(context.Background(), "panemux", "worker", "orch", "payload"))
	body, err := os.ReadFile(capture)
	require.NoError(t, err)
	assert.Equal(t, "payload", string(body))
}

func TestLocalBoardWriteExecutorMessagesValidationAndResults(t *testing.T) {
	installBoardWriteAgmsgFixture(t, map[string]string{
		"api.sh": `#!/bin/sh
printf '%s\n' \
  '{"type":"message_sent","id":"m2","team":"panemux","from":"worker","to":"orch","body":"payload"}' \
  '' 'not json' '{"type":"other","id":"ignored"}'
`,
	})
	executor := localBoardWriteExecutor{home: boardWriteHome}
	_, err := executor.Messages(context.Background(), "bad/team", "", 10)
	require.Error(t, err)

	rows, err := executor.Messages(context.Background(), "panemux", "", 10)
	require.NoError(t, err)
	require.Equal(t,
		[]boardWriteHistoryRow{{ID: "m2", Team: "panemux", From: "worker", To: "orch", Body: "payload"}}, rows)

	installBoardWriteAgmsgFixture(t, map[string]string{
		"api.sh": "#!/bin/sh\necho history problem >&2\nexit 8\n",
	})
	_, err = executor.Messages(context.Background(), "panemux", "", 10)
	require.ErrorContains(t, err, "history problem")
}

func TestBoardWriteStatePathAndDefaultHandlerFailures(t *testing.T) {
	t.Run("state path requires an absolute home", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", "")
		homedir.SetForTest(t, "relative-home")
		_, err := boardWriteStatePath()
		require.ErrorContains(t, err, "absolute")
	})

	t.Run("state path unavailable", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", "")
		homedir.SetFailingForTest(t, errors.New("no home"))
		_, err := boardWriteStatePath()
		require.ErrorContains(t, err, "agent state home directory")
		handler := newDefaultBoardWriteHandler(boardWriteStatePath, boardWriteHome)
		first := handler.Write(context.Background(), validBoardWriteRequest())
		second := handler.Write(context.Background(), validBoardWriteRequest())
		require.Error(t, first)
		require.Equal(t, first, second, "the construction failure is cached instead of retried for every write")
	})

	t.Run("relative XDG state home is rejected", func(t *testing.T) {
		homedir.SetForTest(t, t.TempDir())
		t.Setenv("XDG_STATE_HOME", "relative-state")
		_, err := boardWriteStatePath()
		require.ErrorContains(t, err, "absolute")
	})

	t.Run("write reaches the durable store", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", "")
		home := t.TempDir()
		homedir.SetForTest(t, home)
		t.Setenv("HOME", home)
		path, err := boardWriteStatePath()
		require.NoError(t, err)
		require.Equal(t, "board-writes.json", filepath.Base(path))
		handler := newDefaultBoardWriteHandler(boardWriteStatePath, boardWriteHome)
		require.Error(t, handler.Write(context.Background(), validBoardWriteRequest()))
	})
}
