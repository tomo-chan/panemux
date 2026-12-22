package session

import (
	"encoding/json"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/homedir"
	"panemux/internal/ports"

	"panemux/internal/testcap"
)

type fakeFileInfo struct {
	name        string
	size        int64
	modTimeUnix int64
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return f.size }
func (f fakeFileInfo) Mode() os.FileMode  { return 0600 }
func (f fakeFileInfo) ModTime() time.Time { return time.Unix(f.modTimeUnix, 0) }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return nil }

func TestNewLocal_Default(t *testing.T) {
	testcap.RequirePTY(t)
	sess, err := NewLocal("test-id", "", "", "Test Title")
	require.NoError(t, err)
	defer sess.Close()

	assert.Equal(t, "test-id", sess.ID())
	assert.Equal(t, TypeLocal, sess.Type())
	assert.Equal(t, "Test Title", sess.Title())
	assert.Equal(t, StateConnected, sess.State())
}

func TestNewLocal_ExplicitShell(t *testing.T) {
	testcap.RequirePTY(t)
	sess, err := NewLocal("test-id", "/bin/sh", "", "shell test")
	require.NoError(t, err)
	defer sess.Close()

	assert.Equal(t, StateConnected, sess.State())
}

func TestNewLocal_InvalidShell_Error(t *testing.T) {
	_, err := NewLocal("test-id", "/nonexistent/shell/xyz", "", "bad shell")
	assert.Error(t, err)
}

func TestNewLocal_State(t *testing.T) {
	testcap.RequirePTY(t)
	sess, err := NewLocal("state-test", "/bin/sh", "", "state")
	require.NoError(t, err)
	defer sess.Close()

	assert.Equal(t, StateConnected, sess.State())
}

func TestNewLocal_Write_Read(t *testing.T) {
	testcap.RequirePTY(t)
	sess, err := NewLocal("rw-test", "/bin/sh", "", "rw")
	require.NoError(t, err)
	defer sess.Close()

	_, err = sess.Write([]byte("echo hi\n"))
	require.NoError(t, err)

	type result struct {
		err error
		n   int
	}
	ch := make(chan result, 1)
	go func() {
		buf := make([]byte, 1024)
		n, err := sess.Read(buf)
		ch <- result{err: err, n: n}
	}()

	select {
	case r := <-ch:
		assert.NoError(t, r.err)
		assert.Greater(t, r.n, 0)
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for session read")
	}
}

func TestNewLocal_Resize(t *testing.T) {
	testcap.RequirePTY(t)
	sess, err := NewLocal("resize-test", "/bin/sh", "", "resize")
	require.NoError(t, err)
	defer sess.Close()

	err = sess.Resize(120, 40)
	assert.NoError(t, err)
}

func TestNewLocal_Close(t *testing.T) {
	testcap.RequirePTY(t)
	sess, err := NewLocal("close-test", "/bin/sh", "", "close")
	require.NoError(t, err)

	err = sess.Close()
	assert.NoError(t, err)

	// Allow background goroutine to update state
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, StateExited, sess.State())
}

func TestNewLocal_RelativeShell_Error(t *testing.T) {
	_, err := NewLocal("test-id", "sh", "", "relative shell")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "absolute path")
}

func TestNewLocal_WithCwd(t *testing.T) {
	testcap.RequirePTY(t)
	tmpDir := os.TempDir()
	sess, err := NewLocal("cwd-test", "/bin/sh", tmpDir, "cwd")
	require.NoError(t, err)
	defer sess.Close()

	assert.Equal(t, StateConnected, sess.State())
}

func TestLocalSessionGetCWD(t *testing.T) {
	testcap.RequirePTY(t)
	tmpDir := os.TempDir()
	sess, err := NewLocal("cwd-live-test", "/bin/sh", tmpDir, "cwd-live")
	require.NoError(t, err)
	defer sess.Close()

	cwd, err := sess.GetCWD()
	require.NoError(t, err)
	assert.NotEmpty(t, cwd)
}

func TestNewTmuxLocal_InvalidSessionName_Error(t *testing.T) {
	_, err := NewTmuxLocal("tmux-id", "title", "bad;session", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid tmux session name")
}

func TestTmuxLocalArgs_EmptyCwd_NoDashC(t *testing.T) {
	args := tmuxLocalArgs("mysession", "")
	assert.Equal(t, []string{tmuxNewSessionSubcommand, "-A", "-s", "mysession"}, args)
}

func TestTmuxLocalArgs_WithCwd_AppendsDashC(t *testing.T) {
	args := tmuxLocalArgs("mysession", "/workspace/user/project")
	assert.Equal(t, []string{tmuxNewSessionSubcommand, "-A", "-s", "mysession", "-c", "/workspace/user/project"}, args)
}

func TestProcessIDArg_RejectsNonPositivePID(t *testing.T) {
	_, err := processIDArg(0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid pid")
}

// TestProcessIDArg_PIDBoundary walks both sides of the boundary. The test
// above only pins 0; without the accepting cases nothing said the guard stops
// at exactly the right place. Issue #190.
// Nothing under this test changed on this branch, so the red-check could never
// see it go red: it pins behavior that was already correct and merely
// unasserted. See docs/decisions/quality-gateway.md (D9).
//
//efficacy:exempt pins pre-existing behavior; no implementation under it changed
func TestProcessIDArg_PIDBoundary(t *testing.T) {
	tests := []struct {
		name    string
		want    string
		pid     int
		wantErr bool
	}{
		{name: "negative", pid: -1, wantErr: true},
		{name: "zero", pid: 0, wantErr: true},
		{name: "the lowest usable pid", pid: 1, want: "1"},
		{name: "an ordinary pid", pid: 4242, want: "4242"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			arg, err := processIDArg(tt.pid)
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "invalid pid")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, arg)
		})
	}
}

func TestLocalDirectoryServiceUserPath_RejectsInvalidUsername(t *testing.T) {
	_, err := localDirectoryServiceUserPath("bad/user")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid username")
}

func TestParsePSOutput(t *testing.T) {
	processes, err := parsePSOutput([]byte("  PID  PPID COMMAND\n  101   10 /bin/zsh\n  202  101 codex exec\n"))
	require.NoError(t, err)
	require.Len(t, processes, 2)
	assert.Equal(t, 101, processes[0].PID)
	assert.Equal(t, 10, processes[0].PPID)
	assert.Equal(t, "/bin/zsh", processes[0].Command)
	assert.Equal(t, "codex exec", processes[1].Command)
}

func TestParsePSOutput_InvalidPID(t *testing.T) {
	_, err := parsePSOutput([]byte("PID PPID COMMAND\nabc 1 codex\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse pid")
}

func TestNewestInteractiveAgentDescendantPID(t *testing.T) {
	processes := []processInfo{
		{PID: 100, PPID: 1, Command: "/bin/zsh"},
		{PID: 110, PPID: 100, Command: "git status"},
		{PID: 120, PPID: 100, Command: "codex exec"},
		{PID: 130, PPID: 120, Command: "node helper"},
		{PID: 140, PPID: 100, Command: "claude"},
	}

	pid, ok := newestInteractiveAgentDescendantPID(processes, 100)
	require.True(t, ok)
	assert.Equal(t, 140, pid)
}

func TestNewestInteractiveAgentDescendantPID_NoAgent(t *testing.T) {
	processes := []processInfo{
		{PID: 100, PPID: 1, Command: "/bin/zsh"},
		{PID: 110, PPID: 100, Command: "git status"},
	}

	pid, ok := newestInteractiveAgentDescendantPID(processes, 100)
	assert.False(t, ok)
	assert.Zero(t, pid)
}

func TestNewestInteractiveAgentDescendantPID_IgnoresNonInteractiveAgents(t *testing.T) {
	processes := []processInfo{
		{PID: 100, PPID: 1, Command: "/bin/zsh"},
		{PID: 120, PPID: 100, Command: "codex exec"},
		{PID: 130, PPID: 100, Command: "claude -p"},
		{PID: 140, PPID: 100, Command: "/usr/local/bin/codex"},
	}

	pid, ok := newestInteractiveAgentDescendantPID(processes, 100)
	require.True(t, ok)
	assert.Equal(t, 140, pid)
}

func TestNewestInteractiveAgentDescendantPID_PrefersNewerChildOverInteractiveRoot(t *testing.T) {
	processes := []processInfo{
		{PID: 100, PPID: 1, Command: "codex resume --last"},
		{PID: 140, PPID: 100, Command: "claude"},
		{PID: 150, PPID: 100, Command: "codex exec"},
		{PID: 160, PPID: 100, Command: "codex"},
	}

	pid, ok := newestInteractiveAgentDescendantPID(processes, 100)
	require.True(t, ok)
	assert.Equal(t, 160, pid)
}

func TestDescendantPIDs(t *testing.T) {
	processes := []processInfo{
		{PID: 110, PPID: 100, Command: "/bin/zsh"},
		{PID: 120, PPID: 110, Command: "codex"},
		{PID: 130, PPID: 120, Command: "node helper"},
	}

	ids := descendantPIDs(processes, 110)
	sort.Ints(ids)
	assert.Equal(t, []int{110, 120, 130}, ids)
}

func TestIsInteractiveAgentCommand(t *testing.T) {
	assert.True(t, isInteractiveAgentCommand("codex"))
	assert.True(t, isInteractiveAgentCommand("/usr/local/bin/codex --model gpt-5"))
	assert.True(t, isInteractiveAgentCommand("claude"))
	assert.False(t, isInteractiveAgentCommand("codex exec"))
	assert.False(t, isInteractiveAgentCommand("claude -p"))
	assert.False(t, isInteractiveAgentCommand("claude --print"))
	assert.False(t, isInteractiveAgentCommand("python worker.py"))
}

func mustJSONLine(t *testing.T, value any) string {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	return string(data) + "\n"
}

func codexExecCommandRecord(t *testing.T, cmd, workdir string) string {
	t.Helper()

	type commandArguments struct {
		Cmd     string `json:"cmd"`
		Workdir string `json:"workdir"`
	}
	type responseItemPayload struct {
		Type      string `json:"type"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	}
	argsJSON, err := json.Marshal(commandArguments{Cmd: cmd, Workdir: workdir})
	require.NoError(t, err)

	return mustJSONLine(t, map[string]any{
		"type": "response_item",
		"payload": mustRawJSON(t, responseItemPayload{
			Type:      "function_call",
			Name:      "exec_command",
			Arguments: string(argsJSON),
		}),
	})
}

func mustRawJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()

	data, err := json.Marshal(value)
	require.NoError(t, err)
	return data
}

func TestGetActiveWorkdir_NoDescendantMatchReturnsEmpty(t *testing.T) {
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	originalOpenFilePaths := openFilePathsForPIDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
		openFilePathsForPIDFn = originalOpenFilePaths
	})

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{{PID: 110, PPID: 100, Command: "git status"}}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		if pid == 100 {
			return "/repo/main", nil
		}
		return "", errors.New("should not be called")
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Empty(t, cwds)
}

func TestGetActiveWorkdir_ReturnsAgentDescendantCWD(t *testing.T) {
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
	})

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 210, PPID: 110, Command: "codex exec"},
			{PID: 220, PPID: 110, Command: "codex"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		if pid == 100 {
			return "/repo/main", nil
		}
		assert.Equal(t, 220, pid)
		return "/tmp/panemux-pane-pr-link", nil
	}
	openFilePathsForPIDFn = func(pid int) ([]string, error) {
		return nil, nil
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/tmp/panemux-pane-pr-link"}, cwds)
}

func TestGetActiveWorkdir_PrefersInteractiveAgentDescendantWorkdir(t *testing.T) {
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	originalOpenFilePaths := openFilePathsForPIDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
		openFilePathsForPIDFn = originalOpenFilePaths
	})

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 220, PPID: 110, Command: "codex resume --last"},
			{PID: 230, PPID: 220, Command: "node helper"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 100:
			return "/repo/main", nil
		case 220:
			return "/repo/main", nil
		case 230:
			return "/tmp/panemux-pane-pr-link", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}
	openFilePathsForPIDFn = func(pid int) ([]string, error) {
		return nil, nil
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/tmp/panemux-pane-pr-link"}, cwds)
}

func TestGetActiveWorkdir_PrefersCodexSessionCWD(t *testing.T) {
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	originalOpenFilePaths := openFilePathsForPIDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
		openFilePathsForPIDFn = originalOpenFilePaths
	})

	sessionLog := filepath.Join(t.TempDir(), ".codex", "sessions", "2026", "05", "17", "session.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(sessionLog), 0755))
	content := "" +
		"{\"type\":\"session_meta\",\"payload\":{\"cwd\":\"/repo/main\"}}\n" +
		"{\"type\":\"turn_context\",\"payload\":{\"cwd\":\"/tmp/worktree-from-session\"}}\n"
	require.NoError(t, os.WriteFile(sessionLog, []byte(content), 0600))

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 220, PPID: 110, Command: "codex resume --last"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 100:
			return "/repo/main", nil
		case 220:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}
	openFilePathsForPIDFn = func(pid int) ([]string, error) {
		assert.Equal(t, 220, pid)
		return []string{sessionLog}, nil
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/tmp/worktree-from-session"}, cwds)
}

func TestGetActiveWorkdir_PrefersCodexExecCommandWorkdir(t *testing.T) {
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	originalOpenFilePaths := openFilePathsForPIDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
		openFilePathsForPIDFn = originalOpenFilePaths
	})

	sessionLog := filepath.Join(t.TempDir(), ".codex", "sessions", "2026", "05", "17", "session.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(sessionLog), 0755))
	content := "" +
		"{\"type\":\"session_meta\",\"payload\":{\"cwd\":\"/repo/main\"}}\n" +
		"{\"type\":\"turn_context\",\"payload\":{\"cwd\":\"/repo/main\"}}\n" +
		codexExecCommandRecord(t, "git status", "/tmp/worktree-from-command")
	require.NoError(t, os.WriteFile(sessionLog, []byte(content), 0600))

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 220, PPID: 110, Command: "codex resume --last"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 100:
			return "/repo/main", nil
		case 220:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}
	openFilePathsForPIDFn = func(pid int) ([]string, error) {
		assert.Equal(t, 220, pid)
		return []string{sessionLog}, nil
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/tmp/worktree-from-command"}, cwds)
}

func readCachedTestCWD(path string, parse func([]byte) (string, error)) (string, error) {
	return (localWorkdirHost{}).CachedFileCWD(ports.WorkdirLogRead{
		Path: ports.AbsoluteWorkdirPath(path), Parse: parse,
		Namespace: "cache-test", Label: "cache test log",
	})
}

func TestCachedFileCWD_UsesCachedValueWhenFingerprintUnchanged(t *testing.T) {
	originalReadFile := readFileFn
	originalStatFile := statFileFn
	t.Cleanup(func() {
		readFileFn = originalReadFile
		statFileFn = originalStatFile
		resetAgentLogCache()
	})

	path := filepath.Join(t.TempDir(), "session.jsonl")
	content := []byte("first\n")
	var readCount int
	readFileFn = func(name string) ([]byte, error) {
		readCount++
		assert.Equal(t, path, name)
		return content, nil
	}
	statFileFn = func(name string) (os.FileInfo, error) {
		assert.Equal(t, path, name)
		return fakeFileInfo{name: filepath.Base(name), size: int64(len(content)), modTimeUnix: 100}, nil
	}
	parse := func(data []byte) (string, error) { return strings.TrimSpace(string(data)), nil }

	cwd, err := readCachedTestCWD(path, parse)
	require.NoError(t, err)
	assert.Equal(t, "first", cwd)

	cwd, err = readCachedTestCWD(path, parse)
	require.NoError(t, err)
	assert.Equal(t, "first", cwd)
	assert.Equal(t, 1, readCount)
}

func TestCachedFileCWD_ReReadsWhenFingerprintChanges(t *testing.T) {
	originalReadFile := readFileFn
	originalStatFile := statFileFn
	t.Cleanup(func() {
		readFileFn = originalReadFile
		statFileFn = originalStatFile
		resetAgentLogCache()
	})

	path := filepath.Join(t.TempDir(), "session.jsonl")
	contents := [][]byte{[]byte("first\n"), []byte("second\n")}
	readCount := 0
	statCall := 0
	readFileFn = func(name string) ([]byte, error) {
		assert.Equal(t, path, name)
		data := contents[readCount]
		readCount++
		return data, nil
	}
	statFileFn = func(name string) (os.FileInfo, error) {
		assert.Equal(t, path, name)
		info := fakeFileInfo{
			name:        filepath.Base(name),
			size:        int64(len(contents[min(statCall, len(contents)-1)])),
			modTimeUnix: int64(100 + statCall),
		}
		statCall++
		return info, nil
	}
	parse := func(data []byte) (string, error) { return strings.TrimSpace(string(data)), nil }

	cwd, err := readCachedTestCWD(path, parse)
	require.NoError(t, err)
	assert.Equal(t, "first", cwd)

	cwd, err = readCachedTestCWD(path, parse)
	require.NoError(t, err)
	assert.Equal(t, "second", cwd)
	assert.Equal(t, 2, readCount)
}

func TestGetActiveWorkdir_PrefersClaudeTranscriptWorktree(t *testing.T) {
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
	})

	homeDir := t.TempDir()
	homedir.SetForTest(t, homeDir)

	sessionMetaPath := filepath.Join(homeDir, ".claude", "sessions", "220.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(sessionMetaPath), 0755))
	require.NoError(t, os.WriteFile(sessionMetaPath, []byte(
		`{"pid":220,"sessionId":"session-123","cwd":"/repo/main"}`,
	), 0600))

	transcriptPath := filepath.Join(homeDir, ".claude", "projects", "-repo-main", "session-123.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(transcriptPath), 0755))
	require.NoError(t, os.WriteFile(transcriptPath, []byte(
		"{\"type\":\"assistant\",\"cwd\":\"/tmp/panemux-worktree\","+
			"\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"ok\"}]}}\n",
	), 0600))

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 220, PPID: 110, Command: "claude"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 100:
			return "/repo/main", nil
		case 220:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/tmp/panemux-worktree"}, cwds)
}

func TestGetActiveWorkdir_PrefersClaudeTranscriptWorktree_WithDotInCWD(t *testing.T) {
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
	})

	homeDir := t.TempDir()
	homedir.SetForTest(t, homeDir)

	sessionMetaPath := filepath.Join(homeDir, ".claude", "sessions", "220.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(sessionMetaPath), 0755))
	require.NoError(t, os.WriteFile(sessionMetaPath, []byte(
		`{"pid":220,"sessionId":"session-123","cwd":"/Users/dev.user/development/panemux"}`,
	), 0600))

	transcriptPath := filepath.Join(
		homeDir,
		".claude",
		"projects",
		"-Users-dev-user-development-panemux",
		"session-123.jsonl",
	)
	require.NoError(t, os.MkdirAll(filepath.Dir(transcriptPath), 0755))
	require.NoError(t, os.WriteFile(transcriptPath, []byte(
		"{\"type\":\"assistant\",\"cwd\":\"/tmp/panemux-worktree\","+
			"\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"ok\"}]}}\n",
	), 0600))

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 220, PPID: 110, Command: "claude"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 100, 220:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/tmp/panemux-worktree"}, cwds)
}

func TestGetActiveWorkdir_ClaudeSessionScanSkipsUnreadableMetadata(t *testing.T) {
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	originalReadFile := readFileFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
		readFileFn = originalReadFile
	})

	homeDir := t.TempDir()
	homedir.SetForTest(t, homeDir)

	badSessionPath := filepath.Join(homeDir, ".claude", "sessions", "100.json")
	goodSessionPath := filepath.Join(homeDir, ".claude", "sessions", "220.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(badSessionPath), 0755))
	require.NoError(t, os.WriteFile(goodSessionPath, []byte(
		`{"pid":220,"sessionId":"session-123","cwd":"/repo/main"}`,
	), 0600))

	transcriptPath := filepath.Join(homeDir, ".claude", "projects", "-repo-main", "session-123.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(transcriptPath), 0755))
	worktreeFile := filepath.Join(t.TempDir(), "panemux-worktree", "AGENTS.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(worktreeFile), 0755))
	require.NoError(t, os.WriteFile(worktreeFile, []byte("test"), 0600))
	require.NoError(t, os.WriteFile(transcriptPath, []byte(
		"{\"type\":\"file-history-snapshot\",\"snapshot\":{\"trackedFileBackups\":{\""+
			worktreeFile+
			"\":{}}}}\n",
	), 0600))

	readFileFn = func(path string) ([]byte, error) {
		if path == badSessionPath {
			return nil, errors.New("transient read failure")
		}
		return os.ReadFile(path)
	}

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 220, PPID: 110, Command: "claude"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 100, 220:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Dir(worktreeFile)}, cwds)
}

func TestGetActiveWorkdir_ClaudeSessionScanRejectsInvalidSessionID(t *testing.T) {
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
	})

	homeDir := t.TempDir()
	homedir.SetForTest(t, homeDir)

	sessionMetaPath := filepath.Join(homeDir, ".claude", "sessions", "220.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(sessionMetaPath), 0755))
	require.NoError(t, os.WriteFile(sessionMetaPath, []byte(
		`{"pid":220,"sessionId":"../../etc/shadow","cwd":"/repo/main"}`,
	), 0600))

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 220, PPID: 110, Command: "claude"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 100, 220:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/repo/main"}, cwds)
}

func setUpClaudeSessionTranscripts(t *testing.T, homeDir string) (sessionMetaPath, transcriptPath string) {
	t.Helper()

	sessionMetaPath = filepath.Join(homeDir, ".claude", "sessions", "220.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(sessionMetaPath), 0755))
	require.NoError(t, os.WriteFile(sessionMetaPath, []byte(
		`{"pid":220,"sessionId":"session-123","cwd":"/repo/main"}`,
	), 0600))

	transcriptPath = filepath.Join(homeDir, ".claude", "projects", "-repo-main", "session-123.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(transcriptPath), 0755))
	return sessionMetaPath, transcriptPath
}

func claudeAssistantCWDRecord(cwd string) string {
	return "{\"type\":\"assistant\",\"cwd\":\"" + cwd + "\"," +
		"\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"ok\"}]}}\n"
}

func TestGetActiveWorkdirs_EmptySubagentsDirectory(t *testing.T) {
	// Distinct from TestGetActiveWorkdirs_NoSubagentsDirectory_BackwardCompatible:
	// here the "subagents" directory exists but contains no transcript files,
	// rather than not existing at all.
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
	})

	homeDir := t.TempDir()
	homedir.SetForTest(t, homeDir)

	_, transcriptPath := setUpClaudeSessionTranscripts(t, homeDir)
	require.NoError(t, os.WriteFile(
		transcriptPath,
		[]byte(claudeAssistantCWDRecord("/tmp/panemux-worktree")),
		0600,
	))
	subagentsDir := filepath.Join(filepath.Dir(transcriptPath), "session-123", "subagents")
	require.NoError(t, os.MkdirAll(subagentsDir, 0755))

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 220, PPID: 110, Command: "claude"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 100, 220:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/tmp/panemux-worktree"}, cwds)
}

func TestGetActiveWorkdirs_IncludesSubagentTranscriptWorktree(t *testing.T) {
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
	})

	homeDir := t.TempDir()
	homedir.SetForTest(t, homeDir)

	// Parent transcript never leaves the base repo; only a subagent transcript
	// actually visited a sibling worktree, mirroring the real-world case where
	// a delegated Task subagent does the worktree-relative work.
	_, transcriptPath := setUpClaudeSessionTranscripts(t, homeDir)
	require.NoError(t, os.WriteFile(
		transcriptPath,
		[]byte(claudeAssistantCWDRecord("/repo/main")),
		0600,
	))

	subagentsDir := filepath.Join(filepath.Dir(transcriptPath), "session-123", "subagents")
	require.NoError(t, os.MkdirAll(subagentsDir, 0755))
	require.NoError(t, os.WriteFile(
		filepath.Join(subagentsDir, "agent-a1.jsonl"),
		[]byte(claudeAssistantCWDRecord("/repo/worktree-a")),
		0600,
	))

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 220, PPID: 110, Command: "claude"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 100, 220:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/repo/main", "/repo/worktree-a"}, cwds)
}

func TestGetActiveWorkdirs_MultipleSubagentTranscripts_AllDistinctWorktreesReturned(t *testing.T) {
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
	})

	homeDir := t.TempDir()
	homedir.SetForTest(t, homeDir)

	_, transcriptPath := setUpClaudeSessionTranscripts(t, homeDir)
	require.NoError(t, os.WriteFile(
		transcriptPath,
		[]byte(claudeAssistantCWDRecord("/repo/main")),
		0600,
	))

	subagentsDir := filepath.Join(filepath.Dir(transcriptPath), "session-123", "subagents")
	require.NoError(t, os.MkdirAll(subagentsDir, 0755))
	require.NoError(t, os.WriteFile(
		filepath.Join(subagentsDir, "agent-a1.jsonl"),
		[]byte(claudeAssistantCWDRecord("/repo/worktree-a")),
		0600,
	))
	require.NoError(t, os.WriteFile(
		filepath.Join(subagentsDir, "agent-a2.jsonl"),
		[]byte(claudeAssistantCWDRecord("/repo/worktree-b")),
		0600,
	))
	// A subagent that stayed in the same worktree as the parent should not
	// produce a duplicate entry.
	require.NoError(t, os.WriteFile(
		filepath.Join(subagentsDir, "agent-a3.jsonl"),
		[]byte(claudeAssistantCWDRecord("/repo/main")),
		0600,
	))

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 220, PPID: 110, Command: "claude"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 100, 220:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/repo/main", "/repo/worktree-a", "/repo/worktree-b"}, cwds)
}

func TestGetActiveWorkdirs_StaleSubagentTranscriptStillIncluded(t *testing.T) {
	// Confirms there is no recency/time-window filter: a subagent transcript
	// with an old modification time is still returned as a candidate.
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
	})

	homeDir := t.TempDir()
	homedir.SetForTest(t, homeDir)

	_, transcriptPath := setUpClaudeSessionTranscripts(t, homeDir)
	require.NoError(t, os.WriteFile(
		transcriptPath,
		[]byte(claudeAssistantCWDRecord("/repo/main")),
		0600,
	))

	subagentsDir := filepath.Join(filepath.Dir(transcriptPath), "session-123", "subagents")
	require.NoError(t, os.MkdirAll(subagentsDir, 0755))
	oldAgentPath := filepath.Join(subagentsDir, "agent-old.jsonl")
	require.NoError(t, os.WriteFile(
		oldAgentPath,
		[]byte(claudeAssistantCWDRecord("/repo/worktree-old")),
		0600,
	))
	oldTime := time.Now().Add(-90 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(oldAgentPath, oldTime, oldTime))

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 220, PPID: 110, Command: "claude"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 100, 220:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/repo/main", "/repo/worktree-old"}, cwds)
}

func TestGetActiveWorkdirs_NoSubagentsDirectory_BackwardCompatible(t *testing.T) {
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
	})

	homeDir := t.TempDir()
	homedir.SetForTest(t, homeDir)

	_, transcriptPath := setUpClaudeSessionTranscripts(t, homeDir)
	require.NoError(t, os.WriteFile(
		transcriptPath,
		[]byte(claudeAssistantCWDRecord("/tmp/panemux-worktree")),
		0600,
	))
	// No subagents directory is created at all (older session layout).

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 220, PPID: 110, Command: "claude"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 100, 220:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/tmp/panemux-worktree"}, cwds)
}

func TestGetActiveWorkdirs_CorruptSubagentTranscriptIgnored(t *testing.T) {
	sess := &LocalSession{pid: 100}

	originalListProcesses := listProcessesFn
	originalGetPIDCWD := getPIDCWDFn
	t.Cleanup(func() {
		listProcessesFn = originalListProcesses
		getPIDCWDFn = originalGetPIDCWD
	})

	homeDir := t.TempDir()
	homedir.SetForTest(t, homeDir)

	_, transcriptPath := setUpClaudeSessionTranscripts(t, homeDir)
	require.NoError(t, os.WriteFile(
		transcriptPath,
		[]byte(claudeAssistantCWDRecord("/repo/main")),
		0600,
	))

	subagentsDir := filepath.Join(filepath.Dir(transcriptPath), "session-123", "subagents")
	require.NoError(t, os.MkdirAll(subagentsDir, 0755))
	// Empty/corrupt subagent transcripts should be skipped without affecting
	// resolution of the other, well-formed subagent transcript.
	require.NoError(t, os.WriteFile(filepath.Join(subagentsDir, "agent-empty.jsonl"), []byte(""), 0600))
	require.NoError(t, os.WriteFile(
		filepath.Join(subagentsDir, "agent-corrupt.jsonl"),
		[]byte("not json at all\n"),
		0600,
	))
	require.NoError(t, os.WriteFile(
		filepath.Join(subagentsDir, "agent-good.jsonl"),
		[]byte(claudeAssistantCWDRecord("/repo/worktree-good")),
		0600,
	))

	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 110, PPID: 100, Command: "/bin/zsh"},
			{PID: 220, PPID: 110, Command: "claude"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 100, 220:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}

	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/repo/main", "/repo/worktree-good"}, cwds)
}

func TestValidateShell_InEtcShells_OK(t *testing.T) {
	got, err := validateShell("/bin/sh")
	assert.NoError(t, err)
	assert.Equal(t, "/bin/sh", got)
}

func TestValidateShell_NotInEtcShells_Error(t *testing.T) {
	// Create a real executable that is not listed in /etc/shells.
	dir := t.TempDir()
	fakePath := dir + "/fakeshell"
	require.NoError(t, os.WriteFile(fakePath, []byte("#!/bin/sh\n"), 0755)) //nolint:gosec // G306: executable fixture

	_, err := validateShell(fakePath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not an allowed shell")
}

func TestValidateShell_InvalidChars_Error(t *testing.T) {
	_, err := validateShell("/bin/sh; rm -rf /")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid characters")
}

func TestDetectLocalShell_ReturnsAbsolutePath(t *testing.T) {
	testcap.RequireDscl(t)
	shell, err := DetectLocalShell()
	require.NoError(t, err)
	assert.True(t, filepath.IsAbs(shell), "expected absolute shell path, got %q", shell)
}

func TestDetectLocalShellFrom_MatchesCurrentUID(t *testing.T) {
	currentUser, err := user.Current()
	require.NoError(t, err)

	// Build content with the current user's entry mapping to /usr/bin/bash.
	// Only prepend a separate root entry if we are NOT root, to avoid having
	// two lines with the same UID (which would cause the first one to win).
	var content string
	if currentUser.Uid != "0" {
		content = "root:x:0:0:root:/root:/bin/false\n"
	}
	content += currentUser.Username + ":x:" + currentUser.Uid + ":1000::/home/user:/usr/bin/bash\n"
	tmpFile := filepath.Join(t.TempDir(), "passwd")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	shell, err := detectLocalShellFrom(tmpFile)
	require.NoError(t, err)
	assert.Equal(t, "/usr/bin/bash", shell)
}

func TestDetectLocalShellFrom_UserNotFound_Error(t *testing.T) {
	content := "nobody:x:99999:99999::/nonexistent:/bin/false\n"
	tmpFile := filepath.Join(t.TempDir(), "passwd")
	require.NoError(t, os.WriteFile(tmpFile, []byte(content), 0600))

	_, err := detectLocalShellFrom(tmpFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "shell not found")
}

func TestDetectLocalShellDscl_ParsesOutput(t *testing.T) {
	runner := func(username string) ([]byte, error) {
		return []byte("UserShell: /bin/zsh\n"), nil
	}
	shell, err := detectLocalShellDscl("tomo", runner)
	require.NoError(t, err)
	assert.Equal(t, "/bin/zsh", shell)
}

func TestDetectLocalShellDscl_NoUserShellLine_Error(t *testing.T) {
	runner := func(username string) ([]byte, error) {
		return []byte("No such key: UserShell\n"), nil
	}
	_, err := detectLocalShellDscl("tomo", runner)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "UserShell not found")
}

func TestTmuxLocalSessionGetActiveWorkdir_UsesPanePIDAndBaseCWD(t *testing.T) {
	prevTmuxOutput := tmuxLocalOutputFn
	prevListProcesses := listProcessesFn
	prevGetPIDCWD := getPIDCWDFn
	t.Cleanup(func() {
		tmuxLocalOutputFn = prevTmuxOutput
		listProcessesFn = prevListProcesses
		getPIDCWDFn = prevGetPIDCWD
	})

	tmuxLocalOutputFn = func(args ...string) ([]byte, error) {
		switch {
		case len(args) == 5 && args[4] == "#{pane_pid}":
			return []byte("220\n"), nil
		case len(args) == 5 && args[4] == "#{pane_current_path}":
			return []byte("/repo/main\n"), nil
		default:
			return nil, errors.New("unexpected tmux args")
		}
	}
	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 220, PPID: 1, Command: "zsh"},
			{PID: 230, PPID: 220, Command: "codex"},
			{PID: 240, PPID: 230, Command: "node helper"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 240:
			return "/tmp/worktree", nil
		case 230:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}

	sess := &TmuxLocalSession{tmuxSession: "demo"}
	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/tmp/worktree"}, cwds)
}

func TestTmuxLocalSessionGetActiveWorkdir_PrefersCodexExecCommandWorkdir(t *testing.T) {
	prevTmuxOutput := tmuxLocalOutputFn
	prevListProcesses := listProcessesFn
	prevGetPIDCWD := getPIDCWDFn
	prevOpenFilePaths := openFilePathsForPIDFn
	t.Cleanup(func() {
		tmuxLocalOutputFn = prevTmuxOutput
		listProcessesFn = prevListProcesses
		getPIDCWDFn = prevGetPIDCWD
		openFilePathsForPIDFn = prevOpenFilePaths
	})

	sessionLog := filepath.Join(t.TempDir(), ".codex", "sessions", "2026", "05", "17", "session.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(sessionLog), 0755))
	content := "" +
		"{\"type\":\"session_meta\",\"payload\":{\"cwd\":\"/repo/main\"}}\n" +
		"{\"type\":\"turn_context\",\"payload\":{\"cwd\":\"/repo/main\"}}\n" +
		codexExecCommandRecord(t, "go test ./...", "/tmp/tmux-worktree-from-command")
	require.NoError(t, os.WriteFile(sessionLog, []byte(content), 0600))

	tmuxLocalOutputFn = func(args ...string) ([]byte, error) {
		switch {
		case len(args) == 5 && args[4] == "#{pane_pid}":
			return []byte("220\n"), nil
		case len(args) == 5 && args[4] == "#{pane_current_path}":
			return []byte("/repo/main\n"), nil
		default:
			return nil, errors.New("unexpected tmux args")
		}
	}
	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 220, PPID: 1, Command: "zsh"},
			{PID: 230, PPID: 220, Command: "codex"},
		}, nil
	}
	getPIDCWDFn = func(pid int) (string, error) {
		switch pid {
		case 230:
			return "/repo/main", nil
		default:
			return "", errors.New("unexpected pid")
		}
	}
	openFilePathsForPIDFn = func(pid int) ([]string, error) {
		assert.Equal(t, 230, pid)
		return []string{sessionLog}, nil
	}

	sess := &TmuxLocalSession{tmuxSession: "demo"}
	cwds, err := sess.GetActiveWorkdirs()
	require.NoError(t, err)
	assert.Equal(t, []string{"/tmp/tmux-worktree-from-command"}, cwds)
}

func TestTmuxLocalSessionGetActiveWorkdir_WhenPanePIDIsCodex_PrefersCodexExecCommandWorkdir(t *testing.T) {
	sessionLog := filepath.Join(t.TempDir(), ".codex", "sessions", "2026", "05", "17", "session.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(sessionLog), 0755))
	require.NoError(t, os.WriteFile(
		sessionLog,
		[]byte(
			"{\"type\":\"session_meta\",\"payload\":{\"cwd\":\"/repo/main\"}}\n"+
				"{\"type\":\"turn_context\",\"payload\":{\"cwd\":\"/repo/main\"}}\n"+
				codexExecCommandRecord(t, "go test ./...", "/tmp/tmux-root-codex-worktree"),
		),
		0600,
	))

	originalTmuxLocalOutput := tmuxLocalOutputFn
	originalListProcesses := listProcessesFn
	originalOpenFilePaths := openFilePathsForPIDFn
	t.Cleanup(func() {
		tmuxLocalOutputFn = originalTmuxLocalOutput
		listProcessesFn = originalListProcesses
		openFilePathsForPIDFn = originalOpenFilePaths
	})

	tmuxLocalOutputFn = func(args ...string) ([]byte, error) {
		switch {
		case len(args) == 5 &&
			args[0] == "display-message" &&
			args[1] == "-p" &&
			args[2] == "-t" &&
			args[3] == "demo" &&
			args[4] == "#{pane_pid}":
			return []byte("220\n"), nil
		case len(args) == 5 &&
			args[0] == "display-message" &&
			args[1] == "-p" &&
			args[2] == "-t" &&
			args[3] == "demo" &&
			args[4] == "#{pane_current_path}":
			return []byte("/repo/main\n"), nil
		default:
			return nil, errors.New("unexpected tmux args")
		}
	}
	listProcessesFn = func() ([]processInfo, error) {
		return []processInfo{
			{PID: 220, PPID: 1, Command: "codex resume --last"},
		}, nil
	}
	openFilePathsForPIDFn = func(pid int) ([]string, error) {
		require.Equal(t, 220, pid)
		return []string{sessionLog}, nil
	}

	cwds, err := tmuxLocalActiveWorkdirs("demo")
	require.NoError(t, err)
	assert.Equal(t, []string{"/tmp/tmux-root-codex-worktree"}, cwds)
}

// The pty reporting the terminal gone is the session's end: the read loop
// ends every subscription on that error, and the state it then reports must
// not still be "connected" because the process monitor has yet to record
// the exit. A read that succeeds leaves the session as it was.
func TestLocalSession_ReadErrorMarksExited(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	s := &LocalSession{id: "read-test", state: StateConnected, ptmx: r}

	_, err = w.Write([]byte("output"))
	require.NoError(t, err)
	buf := make([]byte, 16)
	n, err := s.Read(buf)
	require.NoError(t, err)
	assert.Equal(t, "output", string(buf[:n]))
	assert.Equal(t, StateConnected, s.State())

	require.NoError(t, w.Close())
	_, err = s.Read(buf)
	require.Error(t, err)
	assert.Equal(t, StateExited, s.State())
}

// A shell that exits ends its subscription in the exited state, so the
// WebSocket handler sends the "exited" status the dashboard hides a pane's
// preview on (issue #385), not the "connected" it read while the process
// monitor had yet to record the exit. The race shows on macOS; on Linux the
// monitor usually records the exit first, so this passes there without the
// fix, and TestLocalSession_ReadErrorMarksExited is the deterministic check.
//
//efficacy:exempt its race rarely shows on Linux; TestLocalSession_ReadErrorMarksExited is the red check
func TestNewLocal_ExitEndsTheSubscription(t *testing.T) {
	testcap.RequirePTY(t)
	sess, err := NewLocal("exit-test", "/bin/sh", "", "exit")
	require.NoError(t, err)
	mgr := NewManager()
	mgr.Add(sess)
	t.Cleanup(func() { _ = mgr.Remove("exit-test") })
	_, updates, unsubscribe, ok := mgr.Subscribe("exit-test")
	require.True(t, ok)
	defer unsubscribe()

	_, err = sess.Write([]byte("echo pm385-ready\n"))
	require.NoError(t, err)
	select {
	case <-updates:
		assert.Equal(t, StateConnected, sess.State(), "output that is read leaves the session running")
	case <-time.After(5 * time.Second):
		t.Fatal("the shell printed nothing")
	}

	_, err = sess.Write([]byte("exit\n"))
	require.NoError(t, err)

	deadline := time.After(5 * time.Second)
	for {
		select {
		case _, open := <-updates:
			if !open {
				assert.Equal(t, StateExited, sess.State())
				return
			}
		case <-deadline:
			t.Fatalf("the subscription did not end after the shell exited (state %s)", sess.State())
		}
	}
}
