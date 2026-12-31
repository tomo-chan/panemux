package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/board"
	"panemux/internal/config"
	"panemux/internal/fileops"
	"panemux/internal/homedir"
	"panemux/internal/hostexec"
)

// These are branches `make coverage-blocks` reported as never entered in
// board.go — the wiring that decides which hosts get a board client, which
// agmsg install each one resolves to, and what panemux logs when it cannot
// tell. Issue #195.
//
// Every one of them is a startup decision an operator only ever sees through
// a log line, so a wrong answer here is silent: a host quietly off the board,
// or a stale cursor file quietly ignored.

// isolatedHome points the home-directory seam at a directory this test owns,
// so anything resolving ~/.config/panemux touches the fixture and never the
// developer's real cursor files.
func isolatedHome(t *testing.T) string {
	t.Helper()

	home := t.TempDir()
	homedir.SetForTest(t, home)
	return home
}

// captureBoardLog redirects the standard logger for the test. Everything
// board.go reports at startup is a log line and nothing else — no error is
// returned to a caller — so the log is the only place these decisions are
// observable.
func captureBoardLog(t *testing.T) *bytes.Buffer {
	t.Helper()

	var buf bytes.Buffer
	originalWriter := log.Writer()
	originalFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(originalWriter)
		log.SetFlags(originalFlags)
	})
	return &buf
}

func panemuxConfigDir(t *testing.T, home string) string {
	t.Helper()

	dir := filepath.Join(home, ".config", "panemux")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	return dir
}

func boardEnabledConfig(panes ...*config.PaneConfig) *config.Config {
	cfg := configWithPanes(panes...)
	cfg.AgentBoard = config.AgentBoardConfig{Enabled: true, Mode: "monitor", Team: "panemux"}
	return cfg
}

// ── setupBoard ───────────────────────────────────────────────────────────────

func TestSetupBoard_BoardEnabledPane_IsRoutedToItsHost(t *testing.T) {
	isolatedHome(t)
	cfg := boardEnabledConfig(paneConfig("pane-a"))

	pool := hostexec.New(hostexec.Options{})
	t.Cleanup(pool.Close)
	relay := setupBoard(cfg, pool, nil, nil)

	require.NotNil(t, relay)
	assert.Equal(t, map[string]string{"pane-a": "local"}, configuredBoardPanes(cfg, false))
}

// With no agmsg installed the lazy host client probes once, remembers the
// absence, and keeps the rest of the relay alive instead of failing startup.
func TestSetupBoard_NoAgmsgInstall_KeepsALazyRetryableClient(t *testing.T) {
	isolatedHome(t)
	logs := captureBoardLog(t)
	cfg := boardEnabledConfig(paneConfig("pane-a"))

	pool := hostexec.New(hostexec.Options{})
	t.Cleanup(pool.Close)
	relay := setupBoard(cfg, pool, nil, nil)

	require.NotNil(t, relay)
	relay.Poll(context.Background())
	assert.Contains(t, logs.String(), "no agmsg installation")
}

// A cursor file panemux cannot parse is logged and ignored. Startup continues
// with no cursors rather than failing, because the file is a resume
// optimization and losing it costs a re-poll, not correctness.
func TestSetupBoard_UnparsableCursorFile_LogsAndContinues(t *testing.T) {
	home := isolatedHome(t)
	dir := panemuxConfigDir(t, home)
	cursorPath, err := board.DefaultCursorFilePath()
	require.NoError(t, err)
	require.Equal(t, dir, filepath.Dir(cursorPath), "fixture must write where setupBoard reads")
	require.NoError(t, os.WriteFile(cursorPath, []byte("{not json"), 0o600))

	buf := captureBoardLog(t)
	installAgmsg(t, "")
	cfg := boardEnabledConfig(paneConfig("pane-a"))

	pool := hostexec.New(hostexec.Options{})
	t.Cleanup(pool.Close)
	relay := setupBoard(cfg, pool, nil, nil)

	require.NotNil(t, relay)
	assert.Contains(t, buf.String(), "loading relay cursor file")
}

func TestSetupBoard_ValidPersistedState_IsLoadedIntoTheRelay(t *testing.T) {
	home := isolatedHome(t)
	panemuxConfigDir(t, home)

	cursorPath, err := board.DefaultCursorFilePath()
	require.NoError(t, err)
	cursors := []board.CursorEntry{{Host: "local", Team: "panemux", Cursor: "42"}}
	require.NoError(t, board.SaveCursorFile(cursorPath, cursors))

	buf := captureBoardLog(t)
	installAgmsg(t, "")
	cfg := boardEnabledConfig(paneConfig("pane-a"))

	pool := hostexec.New(hostexec.Options{})
	t.Cleanup(pool.Close)
	relay := setupBoard(cfg, pool, nil, nil)

	require.NotNil(t, relay)
	assert.Equal(t, cursors, relay.Cursors(), "the parsed cursors must reach the relay")
	assert.NotContains(t, buf.String(), "loading relay cursor file")
}

// ── agmsg version warning ────────────────────────────────────────────────────

// A home directory that cannot be resolved is a real problem, so the failure is
// logged and returned rather than silently dropping cursor persistence.
func TestPersistHelpers_NoHomeDirectory_LogAndReturnError(t *testing.T) {
	for _, tt := range []struct {
		name    string
		persist func() error
		want    string
	}{
		{
			name: "relay cursors",
			persist: func() error {
				return persistBoardCursors([]board.CursorEntry{{Host: "local", Team: "panemux"}})
			},
			want: "resolving relay cursor file path",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			homedir.SetFailingForTest(t, errNoHomeDir)
			buf := captureBoardLog(t)

			err := tt.persist()

			require.ErrorContains(t, err, tt.want)
			assert.Contains(t, buf.String(), tt.want)
		})
	}
}

// A write that fails partway through — the disk filling, the filesystem going
// read-only — is the failure the temp-file-plus-rename discipline exists to
// survive, and it is also the one the persist helpers' second arm reports and
// returns so the relay keeps the cursor state dirty.
// Neither is reachable against a real filesystem: the file being written is
// one internal/fileops created itself moments earlier, and the suite runs as
// root in CI.
//
// That these two arms are driven from *this* package is the reason the seam is
// a shared package rather than a variable inside internal/board: the callers
// and the tests do not line up, so a package-private override would have been
// invisible from here. Same shape as internal/homedir, same reason (#212).
func TestPersistHelpers_FailureMidWrite_LogAndReturnError(t *testing.T) {
	for _, tt := range []struct {
		persist func() error
		name    string
		want    string
	}{
		{
			name: "relay cursors",
			persist: func() error {
				return persistBoardCursors([]board.CursorEntry{{Host: "local", Team: "panemux"}})
			},
			want: "persisting relay cursor",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			homedir.SetForTest(t, home)
			fileops.SetOpsForTest(t, (&fileops.Spy{WriteErr: errors.New("no space left on device")}).Ops())
			buf := captureBoardLog(t)

			err := tt.persist()

			require.ErrorContains(t, err, "saving relay cursor file")
			assert.Contains(t, buf.String(), tt.want)
			assert.Contains(t, buf.String(), "no space left on device",
				"the underlying failure must survive into the log line, or an operator "+
					"learns only that something went wrong")

			entries, err := os.ReadDir(filepath.Join(home, ".config", "panemux"))
			require.NoError(t, err, "the directory is created before the write fails")
			assert.Empty(t, entries, "no partial or temp file may be left in the operator's config directory")
		})
	}
}
