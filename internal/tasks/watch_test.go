package tasks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeProcs struct {
	list map[watchedProc]string // process -> command line
	err  error
	read int // command lines read
}

func (f *fakeProcs) procs() ([]watchedProc, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []watchedProc
	for p := range f.list {
		out = append(out, p)
	}
	return out, nil
}

func (f *fakeProcs) args(p watchedProc) (string, error) {
	f.read++
	c, ok := f.list[p]
	if !ok {
		return "", errors.New("gone")
	}
	return c, nil
}

func newTestGate(t *testing.T, f *fakeProcs, clock *time.Time) (*changeGate, string) {
	t.Helper()
	home := t.TempDir()
	g := &changeGate{
		home:     home,
		paths:    []string{".claude/sessions", ".codex/state.sqlite"},
		relevant: regexp.MustCompile(`claude|codex`),
		procs:    f.procs,
		args:     f.args,
		now:      func() time.Time { return *clock },
		maxAge:   30 * time.Second,
	}
	return g, home
}

func TestChangeGate_RunsOnlyWhenAnInputChanged(t *testing.T) {
	clock := time.Unix(1000, 0)
	f := &fakeProcs{list: map[watchedProc]string{
		{pid: 1, start: 10}: "/bin/zsh -l",
		{pid: 2, start: 20}: "node /usr/local/bin/claude --resume x",
	}}
	g, home := newTestGate(t, f, &clock)
	sessions := filepath.Join(home, ".claude", "sessions")
	require.NoError(t, os.MkdirAll(sessions, 0o700))

	assert.True(t, g.changed(), "the first look always runs")
	assert.False(t, g.changed(), "nothing changed")
	assert.Equal(t, 2, f.read, "each process's command line is read once")

	f.list[watchedProc{pid: 3, start: 30}] = "git status"
	assert.False(t, g.changed(), "a process no agent rule names is not an input")

	f.list[watchedProc{pid: 4, start: 40}] = "codex --yolo"
	assert.True(t, g.changed(), "an agent process started")
	assert.False(t, g.changed())

	delete(f.list, watchedProc{pid: 2, start: 20})
	assert.True(t, g.changed(), "an agent process ended")

	require.NoError(t, os.WriteFile(filepath.Join(sessions, "a.json"), []byte(`{"status":"busy"}`), 0o600))
	assert.True(t, g.changed(), "a state file appeared")
	assert.False(t, g.changed())
	require.NoError(t, os.WriteFile(filepath.Join(sessions, "a.json"), []byte(`{"status":"waiting"}`), 0o600))
	assert.True(t, g.changed(), "a state file was rewritten")

	require.NoError(t, os.MkdirAll(filepath.Join(home, ".codex"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".codex", "state.sqlite"), []byte("x"), 0o600))
	assert.True(t, g.changed(), "a watched file appeared")

	clock = clock.Add(29 * time.Second)
	assert.False(t, g.changed())
	clock = clock.Add(time.Second)
	assert.True(t, g.changed(), "a run at least every maxAge, for inputs the gate cannot see")
}

func TestChangeGate_RunsWhenItCannotLook(t *testing.T) {
	clock := time.Unix(1000, 0)
	f := &fakeProcs{list: map[watchedProc]string{}}
	g, _ := newTestGate(t, f, &clock)
	assert.True(t, g.changed())
	assert.False(t, g.changed())
	f.err = errors.New("no process table")
	assert.True(t, g.changed())
	assert.True(t, g.changed(), "every time it cannot look")
}

// A process that ends between being listed and having its command line read
// is not classified, so it is read again if it is listed again.
func TestChangeGate_UnreadableCommandLineIsNotRemembered(t *testing.T) {
	clock := time.Unix(1000, 0)
	f := &fakeProcs{list: map[watchedProc]string{}}
	g, _ := newTestGate(t, f, &clock)
	g.procs = func() ([]watchedProc, error) { return []watchedProc{{pid: 9, start: 9}}, nil }
	g.changed()
	g.changed()
	assert.Equal(t, 2, f.read)
}

func TestParseProcArgs2(t *testing.T) {
	buf := []byte{3, 0, 0, 0}
	buf = append(buf, "/usr/bin/node\x00\x00\x00node\x00/bin/claude\x00--resume\x00HOME=/x\x00"...)
	assert.Equal(t, "node /bin/claude --resume", parseProcArgs2(buf))
	assert.Empty(t, parseProcArgs2([]byte{1, 0}))
	assert.Empty(t, parseProcArgs2([]byte{2, 0, 0, 0, 'x'}))
	assert.Equal(t, "node", parseProcArgs2(append([]byte{1, 0, 0, 0}, "\x00\x00node\x00"...)), "an empty executable path")
	assert.Empty(t, parseProcArgs2(append([]byte{1, 0, 0, 0}, "x\x00\x00"...)), "padding to the end and no arguments")
}

// The local live collection runs its script only when the gate sees a
// change, and otherwise answers with the last output and its time; a full
// collection and a failed run are never reused.
func TestRunCollection_ReusesTheLastLiveOutputWhileNothingChanged(t *testing.T) {
	clock := time.Unix(1000, 0)
	calls := 0
	fail := false
	svc := New(Options{
		Now: func() time.Time { return clock },
		RunLocal: func(context.Context, string) ([]byte, error) {
			calls++
			if fail {
				return nil, errors.New("sh failed")
			}
			return fullOutput("::panemux-tasks v2", "::now 1000", "::section ps", "10 1 claude", "::end"), nil
		},
	})
	t.Cleanup(svc.Close)
	f := &fakeProcs{list: map[watchedProc]string{{pid: 10, start: 1}: "claude"}}
	svc.localGate, _ = newTestGate(t, f, &clock)
	live := func() LocalObservation { return svc.ReadLocalObservation(context.Background(), false) }

	first := live()
	clock = clock.Add(5 * time.Second)
	second := live()
	assert.Equal(t, 1, calls, "nothing changed: the last output answers")
	assert.Equal(t, first.CollectedAt(), second.CollectedAt(), "with the time it was taken")

	svc.ReadLocalObservation(context.Background(), true)
	assert.Equal(t, 2, calls, "a full collection always runs")

	f.list[watchedProc{pid: 11, start: 2}] = "codex"
	live()
	assert.Equal(t, 3, calls, "an agent started")

	f.list[watchedProc{pid: 12, start: 3}] = "claude --resume"
	fail = true
	failed := live()
	_, failedTasks := failed.Snapshot("")
	assert.Empty(t, failedTasks)
	fail = false
	live()
	assert.Equal(t, 5, calls, "a failed run is not reused, even with nothing changed since")
}

// A directory the gate may stat but not list still counts by its own time
// and size, so its entries appearing or leaving remain a change.
func TestStatLines_UnlistableDirectory(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.json"), nil, 0o600))
	require.NoError(t, os.Chmod(dir, 0o300))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // G302: restores the temp dir for cleanup
	lines := statLines(dir)
	require.Len(t, lines, 1)
	assert.Contains(t, lines[0], dir)
}

// Codex writes each day's rollouts under sessions/YYYY/MM/DD, so a session
// started yesterday is watched as well as today's.
func TestChangeGate_WatchesTodayAndYesterday(t *testing.T) {
	clock := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)
	f := &fakeProcs{list: map[watchedProc]string{}}
	g, home := newTestGate(t, f, &clock)
	g.paths = []string{"sessions/{today}", "sessions/{yesterday}"}
	g.changed()
	for _, day := range []string{"2026/12/01", "2026/11/30"} {
		dir := filepath.Join(home, "sessions", filepath.FromSlash(day))
		require.NoError(t, os.MkdirAll(dir, 0o700))
		assert.True(t, g.changed(), day)
		assert.False(t, g.changed(), day)
	}
	require.NoError(t, os.MkdirAll(filepath.Join(home, "sessions", "2026", "12", "02"), 0o700))
	assert.False(t, g.changed(), "tomorrow is not watched")
}
