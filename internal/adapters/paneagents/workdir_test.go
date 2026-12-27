package paneagents

import (
	"errors"
	"fmt"
	"iter"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	claudedriver "panemux/internal/adapters/drivers/claude"
	codexdriver "panemux/internal/adapters/drivers/codex"
	devindriver "panemux/internal/adapters/drivers/devin"
	"panemux/internal/agent"
	"panemux/internal/ports"
)

// Every registered agent that declares workdir carries the resolver behind
// its adapter-facing capability, and no other does. The registry composition
// test rejects the reverse mismatch too. The historical test name stays in
// the fixture gate.
func TestWorkdirAdaptersMatchDeclarations(t *testing.T) {
	for _, registration := range agent.DriverRegistrations() {
		assert.Equal(t, registration.Workdir, registration.WorkdirResolver != nil, registration.ID)
	}
}

// A pane finds its agent by the Task rule (issue #375): the rows here are
// the ones the Workdir rule it replaced answered differently.
func TestNewestInteractiveAgentFollowsTheTaskRule(t *testing.T) {
	cases := map[string]bool{
		"node /usr/lib/node_modules/@anthropic-ai/claude-code/cli.js": true,
		"/home/u/.local/share/claude/versions/2.1.3":                  true,
		"claude-code":            true,
		"codex -p exec":          true,
		"codex fix the exec bug": true,
		"codex review":           false,
		"codex mcp-server":       false,
		"codex -m x exec":        false,
		"codex -c k=v exec":      false,
		"devin":                  true,
		"devin fix the tests":    true,
		"devin --resume abc123":  true,
		"devin -p hi":            false,
		"devin acp":              false,
		"devin list":             false,
	}
	for command, want := range cases {
		processes := []ports.PaneProcess{
			{PID: 100, PPID: 1, Command: "/bin/zsh"},
			{PID: 120, PPID: 100, Command: command},
		}
		proc, _, ok := registryResolver().newestInteractiveAgentDescendant(processes, 100)
		assert.Equal(t, want, ok, command)
		if want {
			assert.Equal(t, 120, proc.PID, command)
		}
	}
}

type fakeDevinLock struct {
	sessionID string
	pid       int
}

// fakeWorkdirHost answers the generic host port from maps and records what it
// was asked. It knows nothing about how a driver interprets the answers.
type fakeWorkdirHost struct {
	host           string
	stateFiles     []ports.WorkdirHostFile
	stateErr       error
	projectDirs    []string
	subagents      map[string][]string
	logCWDs        map[string]string
	openFiles      map[int][]string
	devinLocks     []fakeDevinLock
	devinCWDs      map[string]string
	devinSQLiteErr error
	dirsRead       []string
	devinDB        bool
}

func (h *fakeWorkdirHost) HostKey() string { return h.host }

func (h *fakeWorkdirHost) ReadProcessFiles(string, string, int) ([]ports.WorkdirHostFile, error) {
	return h.stateFiles, h.stateErr
}

func (h *fakeWorkdirHost) HomeSubdirFileDirs(ports.HomeSubdirFileLookup) iter.Seq[ports.WorkdirPath] {
	return func(yield func(ports.WorkdirPath) bool) {
		for _, dir := range h.projectDirs {
			h.dirsRead = append(h.dirsRead, dir)
			if !yield(ports.AbsoluteWorkdirPath(dir)) {
				return
			}
		}
	}
}

func (h *fakeWorkdirHost) ListFileNames(dir ports.WorkdirPath, suffix string) ([]string, error) {
	if root, _, home := dir.Home(); home && root == ".devin/locks" {
		var names []string
		for _, lock := range h.devinLocks {
			names = append(names, lock.sessionID+suffix)
		}
		return names, nil
	}
	return h.subagents[dir.String()], nil
}

func (h *fakeWorkdirHost) CachedFileCWD(read ports.WorkdirLogRead) (string, error) {
	return h.logCWDs[read.Path.String()], nil
}

func (h *fakeWorkdirHost) OpenFiles(pid int) ([]string, error) {
	files, ok := h.openFiles[pid]
	if !ok {
		return nil, errors.New("no such process")
	}
	return files, nil
}

func (h *fakeWorkdirHost) OpenHomeFiles(pid int, _ string) ([]string, error) {
	return h.OpenFiles(pid)
}

func (h *fakeWorkdirHost) Processes() ([]ports.WorkdirProcess, error) {
	processes := make([]ports.WorkdirProcess, 0, len(h.devinLocks))
	for _, lock := range h.devinLocks {
		processes = append(processes, ports.WorkdirProcess{PID: lock.pid, PPID: 1})
	}
	return processes, nil
}

func (h *fakeWorkdirHost) ReadFile(path ports.WorkdirPath) ([]byte, error) {
	_, relative, home := path.Home()
	if !home {
		return nil, errors.New("not a lock path")
	}
	sessionID := strings.TrimSuffix(relative, ".lock")
	for _, lock := range h.devinLocks {
		if lock.sessionID == sessionID {
			return []byte(strconv.Itoa(lock.pid)), nil
		}
	}
	return nil, errors.New("unknown lock")
}

func (h *fakeWorkdirHost) FileExists(ports.WorkdirPath) (bool, error) { return h.devinDB, nil }

func (h *fakeWorkdirHost) SQLiteScalar(_ ports.WorkdirPath, query string) (string, error) {
	if h.devinSQLiteErr != nil {
		return "", h.devinSQLiteErr
	}
	const marker = "session_id = '"
	start := strings.Index(query, marker)
	if start < 0 {
		return "", fmt.Errorf("query has no session id: %s", query)
	}
	rest := query[start+len(marker):]
	end := strings.IndexByte(rest, '\'')
	if end < 0 {
		return "", fmt.Errorf("query session id is unterminated: %s", query)
	}
	return h.devinCWDs[rest[:end]], nil
}

func (h *fakeWorkdirHost) RunWorkdirScript(script string) ([]byte, error) {
	for _, lock := range h.devinLocks {
		if !strings.Contains(script, "root="+strconv.Itoa(lock.pid)+"\n") {
			continue
		}
		cwd := ""
		if h.devinDB {
			if h.devinSQLiteErr != nil {
				return nil, h.devinSQLiteErr
			}
			cwd = h.devinCWDs[lock.sessionID]
		}
		return []byte(lock.sessionID + "\t" + cwd + "\n"), nil
	}
	return []byte("\t\n"), nil
}

func withDevinLocks(h *fakeWorkdirHost, locks ...fakeDevinLock) *fakeWorkdirHost {
	h.devinLocks = locks
	h.devinDB = true
	if h.devinCWDs == nil {
		h.devinCWDs = map[string]string{}
	}
	return h
}

func TestClaudeWorkdir_LocateReadsTheStateFileForThePID(t *testing.T) {
	h := &fakeWorkdirHost{host: "devbox", stateFiles: []ports.WorkdirHostFile{
		{Name: "41.json", Data: []byte(`{"pid":41,"sessionId":"other","cwd":"/x"}`)},
		{Name: "bad.json", Data: []byte(`{`)},
		// An optional field of another type no longer hides the session.
		{Name: "42.json", Data: []byte(`{"pid":42,"sessionId":"s-1","cwd":"/workspace/user/project","status":5}`)},
	}}

	got, ok, err := claudedriver.Driver{}.Locate(h, 42)

	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, ports.WorkdirSession{
		Host: "devbox", Agent: string(agent.Claude), SessionID: "s-1",
		PID: 42, CWD: "/workspace/user/project",
	}, got)
}

// The first file whose pid is the process's decides, as before the parsers
// were merged: an unusable one is not passed over for another file that
// names the same pid.
func TestClaudeWorkdir_LocateStopsAtTheFirstFileForThePID(t *testing.T) {
	h := &fakeWorkdirHost{stateFiles: []ports.WorkdirHostFile{
		{Name: "41.json", Data: []byte(`{"pid":"42","sessionId":"s-0","cwd":"/x"}`)},
		{Name: "42.json", Data: []byte(`{"pid":42,"sessionId":"a/b","cwd":"/repo"}`)},
		{Name: "old.json", Data: []byte(`{"pid":42,"sessionId":"s-1","cwd":"/repo"}`)},
	}}
	_, ok, err := claudedriver.Driver{}.Locate(h, 42)
	require.NoError(t, err)
	assert.False(t, ok)

	h.stateFiles[1].Data = []byte(`{"pid":42,"sessionId":"s-2"}`)
	_, ok, err = claudedriver.Driver{}.Locate(h, 42)
	require.NoError(t, err)
	assert.False(t, ok, "a file with no cwd decides too")
}

// A file whose cwd or sessionId is of another type is passed over, as Go's
// struct decoding passed over it before the parsers were merged.
func TestClaudeWorkdir_LocatePassesOverAMistypedFile(t *testing.T) {
	for _, first := range []string{
		`{"pid":42,"sessionId":"s-1","cwd":5}`,
		`{"pid":42,"sessionId":7,"cwd":"/x"}`,
	} {
		h := &fakeWorkdirHost{stateFiles: []ports.WorkdirHostFile{
			{Name: "42.json", Data: []byte(first)},
			{Name: "old.json", Data: []byte(`{"pid":42,"sessionId":"s-2","cwd":"/repo"}`)},
		}}
		got, ok, err := claudedriver.Driver{}.Locate(h, 42)
		require.NoError(t, err, first)
		require.True(t, ok, first)
		assert.Equal(t, "s-2", got.SessionID, first)
	}
}

func TestClaudeWorkdir_LocateFindsNothingUnusable(t *testing.T) {
	cases := map[string]*fakeWorkdirHost{
		"no file":        {},
		"another pid":    {stateFiles: []ports.WorkdirHostFile{{Data: []byte(`{"pid":41,"sessionId":"s","cwd":"/x"}`)}}},
		"no cwd":         {stateFiles: []ports.WorkdirHostFile{{Data: []byte(`{"pid":42,"sessionId":"s"}`)}}},
		"bad session id": {stateFiles: []ports.WorkdirHostFile{{Data: []byte(`{"pid":42,"sessionId":"a/b","cwd":"/x"}`)}}},
	}
	for name, h := range cases {
		_, ok, err := claudedriver.Driver{}.Locate(h, 42)
		require.NoError(t, err, name)
		assert.False(t, ok, name)
	}

	_, ok, err := claudedriver.Driver{}.Locate(&fakeWorkdirHost{stateErr: errors.New("cat failed")}, 42)
	assert.Error(t, err)
	assert.False(t, ok)
}

// The parent transcript and every subagent transcript beside it are read, a
// directory is given up for the next only when nothing under it resolves,
// and each workdir is listed once.
func TestClaudeWorkdir_WorkdirsReadsTheTranscriptsUnderTheFirstDirectoryThatResolves(t *testing.T) {
	h := &fakeWorkdirHost{
		projectDirs: []string{"/p/derived", "/p/probed", "/p/never"},
		subagents:   map[string][]string{"/p/probed/s-1/subagents": {"a.jsonl", "b.jsonl", "c.jsonl"}},
		logCWDs: map[string]string{
			"/p/probed/s-1.jsonl":             "/repo/main",
			"/p/probed/s-1/subagents/a.jsonl": "/repo/wt-a",
			"/p/probed/s-1/subagents/b.jsonl": "/repo/main",
		},
	}
	s := ports.WorkdirSession{Agent: string(agent.Claude), SessionID: "s-1", CWD: "/repo/main"}

	got, err := claudedriver.Driver{}.Workdirs(h, s)

	require.NoError(t, err)
	assert.Equal(t, []string{"/repo/main", "/repo/wt-a"}, got)
	assert.Equal(t, []string{"/p/derived", "/p/probed"}, h.dirsRead)
}

func TestClaudeWorkdir_WorkdirsNeedsASessionIDAndCWD(t *testing.T) {
	h := &fakeWorkdirHost{projectDirs: []string{"/p"}, logCWDs: map[string]string{"/p/s.jsonl": "/repo"}}
	for name, s := range map[string]ports.WorkdirSession{
		"no session id":  {Agent: string(agent.Claude), CWD: "/repo"},
		"bad session id": {Agent: string(agent.Claude), SessionID: "../s", CWD: "/repo"},
		"no cwd":         {Agent: string(agent.Claude), SessionID: "s"},
	} {
		got, err := claudedriver.Driver{}.Workdirs(h, s)
		require.NoError(t, err, name)
		assert.Empty(t, got, name)
	}
	assert.Empty(t, h.dirsRead)
}

func TestCodexWorkdir_LocateFindsTheRolloutTheProcessHasOpen(t *testing.T) {
	rollout := "/home/u/.codex/sessions/2026/10/18/rollout-2026-10-18T10-00-00-0199a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b.jsonl"
	h := &fakeWorkdirHost{host: "devbox", openFiles: map[int][]string{7: {"/dev/null", rollout}}}

	got, ok, err := codexdriver.Driver{}.Locate(h, 7)

	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, ports.WorkdirSession{
		Host: "devbox", Agent: string(agent.Codex), SessionID: "0199a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b",
		PID: 7, Log: rollout,
	}, got)

	_, ok, err = codexdriver.Driver{}.Locate(&fakeWorkdirHost{openFiles: map[int][]string{7: {"/dev/null"}}}, 7)
	require.NoError(t, err)
	assert.False(t, ok, "no rollout open")
	_, _, err = codexdriver.Driver{}.Locate(&fakeWorkdirHost{}, 7)
	assert.Error(t, err)
}

// A session built from a task carries no log; codex finds it by the PID.
func TestCodexWorkdir_WorkdirsReadsTheRollout(t *testing.T) {
	rollout := "/home/u/.codex/sessions/2026/10/18/rollout-x.jsonl"
	h := &fakeWorkdirHost{
		openFiles: map[int][]string{7: {rollout}},
		logCWDs:   map[string]string{rollout: "/repo/wt"},
	}

	got, err := codexdriver.Driver{}.Workdirs(h, ports.WorkdirSession{PID: 7, Log: rollout})
	require.NoError(t, err)
	assert.Equal(t, []string{"/repo/wt"}, got)

	got, err = codexdriver.Driver{}.Workdirs(h, ports.WorkdirSession{PID: 7})
	require.NoError(t, err)
	assert.Equal(t, []string{"/repo/wt"}, got)

	got, err = codexdriver.Driver{}.Workdirs(
		&fakeWorkdirHost{openFiles: map[int][]string{7: nil}}, ports.WorkdirSession{PID: 7},
	)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestDevinWorkdir_LocateUsesTheSessionLockLookup(t *testing.T) {
	h := withDevinLocks(&fakeWorkdirHost{
		host:      "devbox",
		devinCWDs: map[string]string{"persistent-boursin": "/workspace/user/project"},
	}, fakeDevinLock{sessionID: "persistent-boursin", pid: 7})

	got, ok, err := devindriver.Driver{}.Locate(h, 7)

	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, ports.WorkdirSession{
		Host: "devbox", Agent: string(agent.Devin), SessionID: "persistent-boursin",
		PID: 7, CWD: "/workspace/user/project",
	}, got)
}

func TestDevinWorkdir_LocateHandlesMissingAndFailedLookups(t *testing.T) {
	_, ok, err := devindriver.Driver{}.Locate(&fakeWorkdirHost{}, 7)
	require.NoError(t, err)
	assert.False(t, ok, "no session lock means no session")

	lookupErr := errors.New("lock lookup failed")
	h := withDevinLocks(&fakeWorkdirHost{devinSQLiteErr: lookupErr},
		fakeDevinLock{sessionID: "persistent-boursin", pid: 7})
	_, ok, err = devindriver.Driver{}.Locate(h, 7)
	assert.ErrorIs(t, err, lookupErr)
	assert.False(t, ok)

	h = withDevinLocks(&fakeWorkdirHost{}, fakeDevinLock{sessionID: "persistent-boursin", pid: 7})
	h.devinDB = false
	got, ok, err := devindriver.Driver{}.Locate(h, 7)
	require.NoError(t, err)
	assert.True(t, ok, "a lock still locates the process's session when the database is absent")
	assert.Equal(t, "persistent-boursin", got.SessionID)
	assert.Empty(t, got.CWD)
}

func TestDevinWorkdir_WorkdirsUsesTheRecordedCWDOrLocatesIt(t *testing.T) {
	h := withDevinLocks(&fakeWorkdirHost{
		devinCWDs: map[string]string{"persistent-boursin": "/workspace/user/project"},
	}, fakeDevinLock{sessionID: "persistent-boursin", pid: 7})

	got, err := devindriver.Driver{}.Workdirs(h, ports.WorkdirSession{PID: 7, CWD: "/workspace/user/already-known"})
	require.NoError(t, err)
	assert.Equal(t, []string{"/workspace/user/already-known"}, got)

	got, err = devindriver.Driver{}.Workdirs(h, ports.WorkdirSession{PID: 7})
	require.NoError(t, err)
	assert.Equal(t, []string{"/workspace/user/project"}, got)

	got, err = devindriver.Driver{}.Workdirs(&fakeWorkdirHost{}, ports.WorkdirSession{PID: 7})
	require.NoError(t, err)
	assert.Empty(t, got)

	lookupErr := errors.New("lock lookup failed")
	h = withDevinLocks(&fakeWorkdirHost{devinSQLiteErr: lookupErr},
		fakeDevinLock{sessionID: "persistent-boursin", pid: 7})
	_, err = devindriver.Driver{}.Workdirs(h, ports.WorkdirSession{PID: 7})
	assert.ErrorIs(t, err, lookupErr)
}

// resolveSessionWorkdirs is the pane's path through the capability: locate, then
// workdirs; an agent with no resolver resolves nothing.
func TestResolveSessionWorkdirs(t *testing.T) {
	h := &fakeWorkdirHost{
		stateFiles:  []ports.WorkdirHostFile{{Data: []byte(`{"pid":42,"sessionId":"s-1","cwd":"/repo"}`)}},
		projectDirs: []string{"/p"},
		logCWDs:     map[string]string{"/p/s-1.jsonl": "/repo/wt"},
	}
	got, err := registryResolver().resolveSessionWorkdirs(h, string(agent.Claude), 42)
	require.NoError(t, err)
	assert.Equal(t, []string{"/repo/wt"}, got)

	got, err = registryResolver().resolveSessionWorkdirs(h, string(agent.Gemini), 42)
	require.NoError(t, err)
	assert.Empty(t, got)

	got, err = registryResolver().resolveSessionWorkdirs(&fakeWorkdirHost{}, string(agent.Claude), 42)
	require.NoError(t, err)
	assert.Empty(t, got)
}
