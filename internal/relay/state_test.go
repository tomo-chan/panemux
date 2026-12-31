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

	record := WriteRecord{RowID: "row-1", Team: "panemux", From: "worker@local", To: "orch", Body: "payload"}
	state.Sources["ssh:build"] = map[string]*SourceState{"panemux": {Written: &record}}
	require.NoError(t, log.Save(state))
	loaded, err := log.Load()
	require.NoError(t, err)
	require.NotNil(t, loaded.Sources["ssh:build"]["panemux"].Written)
	assert.Equal(t, record, *loaded.Sources["ssh:build"]["panemux"].Written)

	require.NoError(t, os.WriteFile(path, []byte("not-json"), 0600))
	_, err = log.Load()
	require.Error(t, err)
}

func TestFileWriteLogCanonicalizesPersistedBodies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-writes.json")
	legacy := `{"sources":{"ssh:build":{"panemux":{` +
		`"written":{"row_id":"row-1","team":"panemux","from":"worker@local","to":"orch","body":"payload\n\n"},` +
		`"intent":{"row_id":"row-2","team":"panemux","from":"worker@local","to":"orch",` +
		`"body":"pending\n","baseline_id":"baseline"}}}}}`
	require.NoError(t, os.WriteFile(path, []byte(legacy), 0600))
	state, err := (FileWriteLog{Path: path}).Load()
	require.NoError(t, err)
	source := state.Sources["ssh:build"]["panemux"]
	require.NotNil(t, source.Written)
	require.NotNil(t, source.Intent)
	assert.Equal(t, "payload", source.Written.Body)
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
