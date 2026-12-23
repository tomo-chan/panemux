package codex

import (
	"errors"
	"iter"
	"testing"

	"panemux/internal/ports"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type workdirHostFake struct {
	openFiles   []string
	openErr     error
	cachedCWD   string
	cachedErr   error
	cachedReads []ports.WorkdirLogRead
}

func (h *workdirHostFake) HostKey() string { return "" }

func (h *workdirHostFake) ReadProcessFiles(string, string, int) ([]ports.WorkdirHostFile, error) {
	return nil, errors.New("not used")
}

func (h *workdirHostFake) HomeSubdirFileDirs(ports.HomeSubdirFileLookup) iter.Seq[ports.WorkdirPath] {
	return func(func(ports.WorkdirPath) bool) {}
}

func (h *workdirHostFake) ListFileNames(ports.WorkdirPath, string) ([]string, error) {
	return nil, errors.New("not used")
}

func (h *workdirHostFake) CachedFileCWD(read ports.WorkdirLogRead) (string, error) {
	h.cachedReads = append(h.cachedReads, read)
	return h.cachedCWD, h.cachedErr
}

func (h *workdirHostFake) OpenFiles(int) ([]string, error) { return h.openFiles, h.openErr }

func (h *workdirHostFake) Processes() ([]ports.WorkdirProcess, error) {
	return nil, errors.New("not used")
}

func (h *workdirHostFake) OpenHomeFiles(int, string) ([]string, error) {
	return nil, errors.New("not used")
}

func (h *workdirHostFake) ReadFile(ports.WorkdirPath) ([]byte, error) {
	return nil, errors.New("not used")
}

func (h *workdirHostFake) FileExists(ports.WorkdirPath) (bool, error) {
	return false, errors.New("not used")
}

func (h *workdirHostFake) SQLiteScalar(ports.WorkdirPath, string) (string, error) {
	return "", errors.New("not used")
}

func TestCodexWorkdirLocate(t *testing.T) {
	t.Run("finds the rollout and derives its session id", func(t *testing.T) {
		h := &workdirHostFake{openFiles: []string{
			"/tmp/other.log",
			"/home/user/.codex/sessions/2026/05/17/rollout-123e4567-e89b-42d3-a456-426614174000.jsonl",
		}}

		session, ok, err := (Driver{}).Locate(h, 42)

		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, AgentID, session.Agent)
		assert.Equal(t, 42, session.PID)
		assert.Equal(t, "123e4567-e89b-42d3-a456-426614174000", session.SessionID)
		assert.Equal(t,
			"/home/user/.codex/sessions/2026/05/17/rollout-123e4567-e89b-42d3-a456-426614174000.jsonl",
			session.Log,
		)
	})

	t.Run("keeps a rollout whose name has no session id", func(t *testing.T) {
		h := &workdirHostFake{openFiles: []string{"/home/user/.codex/sessions/rollout.jsonl"}}

		session, ok, err := (Driver{}).Locate(h, 42)

		require.NoError(t, err)
		assert.True(t, ok)
		assert.Empty(t, session.SessionID)
	})

	t.Run("finds nothing when no rollout is open", func(t *testing.T) {
		_, ok, err := (Driver{}).Locate(&workdirHostFake{openFiles: []string{"/tmp/other.log"}}, 42)

		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("preserves the open-files error", func(t *testing.T) {
		openErr := errors.New("lsof failed")

		_, _, err := (Driver{}).Locate(&workdirHostFake{openErr: openErr}, 42)

		assert.ErrorIs(t, err, openErr)
	})
}

func TestCodexWorkdirWorkdirs(t *testing.T) {
	const rollout = "/home/user/.codex/sessions/rollout-123e4567-e89b-42d3-a456-426614174000.jsonl"

	t.Run("reads the rollout named by the session", func(t *testing.T) {
		h := &workdirHostFake{cachedCWD: "/workspace/user/project"}

		cwds, err := (Driver{}).Workdirs(h, ports.WorkdirSession{Log: rollout})

		require.NoError(t, err)
		assert.Equal(t, []string{"/workspace/user/project"}, cwds)
		require.Len(t, h.cachedReads, 1)
		assert.Equal(t, rollout, h.cachedReads[0].Path.String())
	})

	t.Run("locates the rollout when the session does not name it", func(t *testing.T) {
		h := &workdirHostFake{
			openFiles: []string{rollout},
			cachedCWD: "/workspace/user/project",
		}

		cwds, err := (Driver{}).Workdirs(h, ports.WorkdirSession{PID: 42})

		require.NoError(t, err)
		assert.Equal(t, []string{"/workspace/user/project"}, cwds)
	})

	t.Run("returns nothing when no rollout can be located", func(t *testing.T) {
		cwds, err := (Driver{}).Workdirs(&workdirHostFake{}, ports.WorkdirSession{PID: 42})

		require.NoError(t, err)
		assert.Empty(t, cwds)
	})

	t.Run("preserves the locate error", func(t *testing.T) {
		openErr := errors.New("lsof failed")

		cwds, err := (Driver{}).Workdirs(&workdirHostFake{openErr: openErr}, ports.WorkdirSession{PID: 42})

		assert.ErrorIs(t, err, openErr)
		assert.Empty(t, cwds)
	})

	t.Run("preserves the rollout read error", func(t *testing.T) {
		readErr := errors.New("rollout unreadable")

		cwds, err := (Driver{}).Workdirs(&workdirHostFake{cachedErr: readErr}, ports.WorkdirSession{Log: rollout})

		assert.ErrorIs(t, err, readErr)
		assert.Empty(t, cwds)
	})

	t.Run("returns nothing when the rollout has no working directory", func(t *testing.T) {
		cwds, err := (Driver{}).Workdirs(&workdirHostFake{}, ports.WorkdirSession{Log: rollout})

		require.NoError(t, err)
		assert.Empty(t, cwds)
	})
}
