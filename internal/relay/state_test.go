package relay

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/homedir"
)

func TestWriteLogPathUsesXDGStateHomeWhenAbsolute(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	path, err := WriteLogPath(AgentScope)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(state, "panemux", "agent", "relay-writes.json"), path)
	path, err = WriteLogPath(ServerScope)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(state, "panemux", "server", "relay-writes.json"), path)
}

func TestWriteLogPathFallsBackToHomeLocalState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	homedir.SetForTest(t, home)
	path, err := WriteLogPath(AgentScope)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".local", "state", "panemux", "agent", "relay-writes.json"), path)
}

func TestWriteLogPathRejectsRelativeXDGStateHomeAndUnknownScope(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "relative-state")
	_, err := WriteLogPath(AgentScope)
	require.Error(t, err)
	_, err = WriteLogPath("other")
	require.Error(t, err)
}

func TestFileWriteLogRoundTripAndCorruptState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	log := FileWriteLog{Path: path}
	state, err := log.Load()
	require.NoError(t, err)
	assert.Empty(t, state.Sources)

	record := writeRecordOf(Write{
		Source: Source{RowID: "row-1"}, Team: "panemux", From: "worker@local", To: "orch", Body: "payload",
	})
	state.Sources["ssh:build"] = map[string]*SourceState{"panemux": {Written: []WriteRecord{record}}}
	require.NoError(t, log.Save(state))
	loaded, err := log.Load()
	require.NoError(t, err)
	require.Len(t, loaded.Sources["ssh:build"]["panemux"].Written, 1)
	assert.Equal(t, record, loaded.Sources["ssh:build"]["panemux"].Written[0])

	require.NoError(t, os.WriteFile(path, []byte("not-json"), 0600))
	_, err = log.Load()
	require.Error(t, err)
}

func TestFileWriteLogCanonicalizesPersistedIntentBody(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	persisted := `{"sources":{"ssh:build":{"panemux":{` +
		`"written":[{"row_id":"row-1","team":"panemux","from":"worker@local","to":"orch",` +
		`"body_sha256":"digest","body_length":7}],` +
		`"intent":{"row_id":"row-2","team":"panemux","from":"worker@local","to":"orch",` +
		`"body_sha256":"digest","body_length":7,"body":"pending\n","baseline_id":"baseline"}}}}}`
	require.NoError(t, os.WriteFile(path, []byte(persisted), 0600))
	state, err := (FileWriteLog{Path: path}).Load()
	require.NoError(t, err)
	source := state.Sources["ssh:build"]["panemux"]
	require.Len(t, source.Written, 1)
	require.NotNil(t, source.Intent)
	assert.Equal(t, "digest", source.Written[0].BodySHA256)
	assert.Equal(t, 7, source.Written[0].BodyLength)
	assert.Equal(t, "pending", source.Intent.Body)
}

func TestFileWriteLogSaveFailurePropagates(t *testing.T) {
	base := t.TempDir()
	notDirectory := filepath.Join(base, "not-a-directory")
	require.NoError(t, os.WriteFile(notDirectory, []byte("file"), 0600))
	err := (FileWriteLog{Path: filepath.Join(notDirectory, "relay-writes.json")}).Save(WriteLogState{})
	require.Error(t, err)
}

func TestWriteLogPathPropagatesHomeFailure(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "")
	homedir.SetFailingForTest(t, errors.New("no home"))
	_, err := WriteLogPath(ServerScope)
	require.ErrorContains(t, err, "no home")
}

func TestFileWriteLogLoadPropagatesReadFailure(t *testing.T) {
	_, err := (FileWriteLog{Path: t.TempDir()}).Load()
	require.ErrorContains(t, err, "read relay write log")
}

func TestFileWriteLogLoadInitializesMissingSourceMap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"sources":null}`), 0600))
	state, err := (FileWriteLog{Path: path}).Load()
	require.NoError(t, err)
	require.NotNil(t, state.Sources)
	assert.Empty(t, state.Sources)
}

func TestFileWriteLogLoadToleratesNullSourceEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"sources":{"ssh:build":{"panemux":null}}}`), 0600))
	state, err := (FileWriteLog{Path: path}).Load()
	require.NoError(t, err)
	assert.Nil(t, state.Sources["ssh:build"]["panemux"])
}

func TestOutboxCursorPathUsesXDGStateHomeAndRejectsBadInput(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	path, err := OutboxCursorPath(AgentScope)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(state, "panemux", "agent", "relay-outbox.json"), path)
	path, err = OutboxCursorPath(ServerScope)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(state, "panemux", "server", "relay-outbox.json"), path)
	_, err = OutboxCursorPath("other")
	require.Error(t, err)
	t.Setenv("XDG_STATE_HOME", "relative")
	_, err = OutboxCursorPath(AgentScope)
	require.Error(t, err)
}

func TestFileCursorStoreRoundTripMissingCorruptAndMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-outbox.json")
	store := FileCursorStore{Path: path}
	_, present, err := store.Load()
	require.NoError(t, err)
	assert.False(t, present)

	want := CursorSnapshot{Team: "panemux", RowID: "row-1", RowHash: "digest"}
	require.NoError(t, store.Save(want))
	snapshot, present, err := store.Load()
	require.NoError(t, err)
	assert.True(t, present)
	assert.Equal(t, want, snapshot)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())

	require.NoError(t, os.WriteFile(path, []byte("not-json"), 0600))
	_, _, err = store.Load()
	require.ErrorContains(t, err, "parse relay outbox cursor")
}

func TestCursorSnapshotValidShapes(t *testing.T) {
	assert.True(t, CursorSnapshot{Team: "panemux", EmptyHistory: true}.valid())
	assert.True(t, CursorSnapshot{Team: "panemux", RowID: "row", RowHash: "hash"}.valid())
	assert.False(t, CursorSnapshot{Team: "panemux"}.valid())
	assert.False(t, CursorSnapshot{Team: "panemux", EmptyHistory: true, RowID: "row"}.valid())
	assert.False(t, CursorSnapshot{RowID: "row", RowHash: "hash"}.valid())
}

func TestFileCursorStoreLoadPropagatesReadFailure(t *testing.T) {
	_, _, err := (FileCursorStore{Path: t.TempDir()}).Load()
	require.ErrorContains(t, err, "read relay outbox cursor")
}

func TestOutboxCursorPathPropagatesHomeFailure(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "")
	homedir.SetFailingForTest(t, errors.New("no home"))
	_, err := OutboxCursorPath(ServerScope)
	require.ErrorContains(t, err, "no home")
}

func TestOutboxCursorPathUsesHomeStateFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", "")
	homedir.SetForTest(t, home)
	path, err := OutboxCursorPath(AgentScope)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".local", "state", "panemux", "agent", "relay-outbox.json"), path)
}
