package claude

import (
	"errors"
	"fmt"
	"iter"
	"testing"

	"panemux/internal/ports"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type workdirHostFake struct {
	processFiles []ports.WorkdirHostFile
	processErr   error
	dirs         []ports.WorkdirPath
	lookup       ports.HomeSubdirFileLookup
	fileCWDs     map[string]string
	fileErrs     map[string]error
	names        map[string][]string
	listErrs     map[string]error
	cachedPaths  []string
}

func (h *workdirHostFake) HostKey() string { return "" }

func (h *workdirHostFake) ReadProcessFiles(string, string, int) ([]ports.WorkdirHostFile, error) {
	return h.processFiles, h.processErr
}

func (h *workdirHostFake) HomeSubdirFileDirs(lookup ports.HomeSubdirFileLookup) iter.Seq[ports.WorkdirPath] {
	h.lookup = lookup
	return func(yield func(ports.WorkdirPath) bool) {
		for _, dir := range h.dirs {
			if !yield(dir) {
				return
			}
		}
	}
}

func (h *workdirHostFake) ListFileNames(dir ports.WorkdirPath, _ string) ([]string, error) {
	if err := h.listErrs[dir.String()]; err != nil {
		return nil, err
	}
	return h.names[dir.String()], nil
}

func (h *workdirHostFake) CachedFileCWD(read ports.WorkdirLogRead) (string, error) {
	key := read.Path.String()
	h.cachedPaths = append(h.cachedPaths, key)
	if err := h.fileErrs[key]; err != nil {
		return "", err
	}
	return h.fileCWDs[key], nil
}

func (h *workdirHostFake) OpenFiles(int) ([]string, error) { return nil, errors.New("not used") }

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

func claudeStateFile(pid int, sessionID, cwd string) ports.WorkdirHostFile {
	return ports.WorkdirHostFile{
		Name: fmt.Sprintf("%d.json", pid),
		Data: []byte(fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":%q}`, pid, sessionID, cwd)),
	}
}

func TestClaudeWorkdirLocate(t *testing.T) {
	t.Run("reads the first usable state file for the process", func(t *testing.T) {
		h := &workdirHostFake{processFiles: []ports.WorkdirHostFile{
			claudeStateFile(41, "other-session", "/workspace/other"),
			claudeStateFile(42, "session-one", "/workspace/user/project"),
			claudeStateFile(42, "session-two", "/workspace/user/later"),
		}}

		session, ok, err := (Driver{}).Locate(h, 42)

		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, AgentID, session.Agent)
		assert.Equal(t, "session-one", session.SessionID)
		assert.Equal(t, 42, session.PID)
		assert.Equal(t, "/workspace/user/project", session.CWD)
	})

	t.Run("passes over a state file whose pid field is invalid", func(t *testing.T) {
		h := &workdirHostFake{processFiles: []ports.WorkdirHostFile{
			{Name: "bad.json", Data: []byte(`{"pid":"42","sessionId":"session-one","cwd":"/workspace/user/project"}`)},
			claudeStateFile(42, "session-one", "/workspace/user/project"),
		}}

		session, ok, err := (Driver{}).Locate(h, 42)

		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, "session-one", session.SessionID)
	})

	t.Run("lets the first matching but unusable state file decide", func(t *testing.T) {
		h := &workdirHostFake{processFiles: []ports.WorkdirHostFile{
			{Name: "42.json", Data: []byte(`{"pid":42,"sessionId":"session-one"}`)},
			claudeStateFile(42, "session-two", "/workspace/user/project"),
		}}

		_, ok, err := (Driver{}).Locate(h, 42)

		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("finds nothing when no state file matches", func(t *testing.T) {
		h := &workdirHostFake{processFiles: []ports.WorkdirHostFile{
			claudeStateFile(41, "other-session", "/workspace/other"),
		}}

		_, ok, err := (Driver{}).Locate(h, 42)

		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("preserves the host lookup error", func(t *testing.T) {
		lookupErr := errors.New("state directory unreadable")

		_, _, err := (Driver{}).Locate(&workdirHostFake{processErr: lookupErr}, 42)

		assert.ErrorIs(t, err, lookupErr)
	})
}

func claudeWorkdirTestDirs() (preferred, other ports.WorkdirPath) {
	return ports.HomeWorkdirPath(".claude/projects", claudeProjectDirName("/workspace/user/project")),
		ports.HomeWorkdirPath(".claude/projects", "other-project")
}

func claudeWorkdirSession() ports.WorkdirSession {
	return ports.WorkdirSession{SessionID: "session-one", CWD: "/workspace/user/project"}
}

func TestClaudeWorkdirWorkdirsNeedsASessionIDAndCWD(t *testing.T) {
	for name, session := range map[string]ports.WorkdirSession{
		"no session id": {CWD: "/workspace/user/project"},
		"no cwd":        {SessionID: "session-one"},
		"bad session id": {
			SessionID: "bad;id",
			CWD:       "/workspace/user/project",
		},
	} {
		t.Run(name, func(t *testing.T) {
			cwds, err := (Driver{}).Workdirs(&workdirHostFake{}, session)

			require.NoError(t, err)
			assert.Empty(t, cwds)
		})
	}
}

func TestClaudeWorkdirWorkdirsReadsTheFirstDirectoryThatResolves(t *testing.T) {
	preferred, other := claudeWorkdirTestDirs()
	mainPath := preferred.Join("session-one.jsonl").String()
	h := &workdirHostFake{
		dirs: []ports.WorkdirPath{other, preferred},
		fileCWDs: map[string]string{
			mainPath: "/workspace/user/project",
		},
	}

	cwds, err := (Driver{}).Workdirs(h, claudeWorkdirSession())

	require.NoError(t, err)
	assert.Equal(t, []string{"/workspace/user/project"}, cwds)
	assert.Equal(t, ".claude/projects", h.lookup.Root)
	assert.Equal(t, claudeProjectDirName("/workspace/user/project"), h.lookup.PreferredDir)
	assert.Equal(t, "session-one.jsonl", h.lookup.Filename)
}

func TestClaudeWorkdirWorkdirsCollectsUniqueSubagentWorkingDirectories(t *testing.T) {
	preferred, _ := claudeWorkdirTestDirs()
	mainPath := preferred.Join("session-one.jsonl").String()
	subagents := preferred.Join("session-one", "subagents").String()
	one := preferred.Join("session-one", "subagents", "one.jsonl").String()
	two := preferred.Join("session-one", "subagents", "two.jsonl").String()
	three := preferred.Join("session-one", "subagents", "three.jsonl").String()
	h := &workdirHostFake{
		dirs: []ports.WorkdirPath{preferred},
		fileCWDs: map[string]string{
			mainPath: "/workspace/user/project",
			one:      "/workspace/user/worktree",
			two:      "/workspace/user/worktree",
		},
		fileErrs: map[string]error{three: errors.New("unreadable transcript")},
		names:    map[string][]string{subagents: {"one.jsonl", "two.jsonl", "three.jsonl"}},
	}

	cwds, err := (Driver{}).Workdirs(h, claudeWorkdirSession())

	require.NoError(t, err)
	assert.Equal(t, []string{"/workspace/user/project", "/workspace/user/worktree"}, cwds)
}

func TestClaudeWorkdirWorkdirsKeepsTheParentWhenSubagentsCannotBeListed(t *testing.T) {
	preferred, _ := claudeWorkdirTestDirs()
	mainPath := preferred.Join("session-one.jsonl").String()
	subagents := preferred.Join("session-one", "subagents").String()
	h := &workdirHostFake{
		dirs:     []ports.WorkdirPath{preferred},
		fileCWDs: map[string]string{mainPath: "/workspace/user/project"},
		listErrs: map[string]error{subagents: errors.New("subagents unreadable")},
	}

	cwds, err := (Driver{}).Workdirs(h, claudeWorkdirSession())

	require.NoError(t, err)
	assert.Equal(t, []string{"/workspace/user/project"}, cwds)
}
