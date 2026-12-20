package tasks

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"panemux/internal/homedir"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/testcap"
)

const (
	codexSessionA = "01a0e2b9-d054-7cc2-9278-a5e25ebcc524"
	codexSessionB = "01a0e2bc-bdf9-71b2-867a-df8302180efe"
)

func rolloutName(stamp, sessionID string) string {
	return "rollout-" + stamp + "-" + sessionID + ".jsonl"
}

// Each row of the codex-open section is one rollout a codex process holds
// open: its pid, how long it has run (ps's etime), the rollout's mtime and
// size, the newest thread_turns row, the last turn event and response item
// the rollout's tail holds, the cwd of its session_meta, and its path.
// writeRollout writes a rollout file under home's ~/.codex/sessions.
func writeRollout(t *testing.T, home, day, name string, lines ...string) string {
	t.Helper()
	dir := filepath.Join(append([]string{home, ".codex", "sessions"}, strings.Split(day, "/")...)...)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600))
	return path
}

func sessionMeta(sessionID, cwd, originator string) string {
	return `{"timestamp":"2026-09-27T11:57:20.745Z","type":"session_meta","payload":{"session_id":"` + sessionID +
		`","id":"` + sessionID + `","cwd":"` + cwd + `","originator":"` + originator + `","source":"cli` +
		`","thread_source":"user","base_instructions":"say \"cwd\":\"/not-this\""}}`
}

// writeCodexHome lays out home's ~/.codex: one stopped rollout, one older
// than 7 days, one at the wrong depth, and the live rollout it returns the
// name and path of — with a thread_turns row for it where sqlite3 is
// installed, which it also reports.
func writeCodexHome(t *testing.T, home string) (live, livePath string, withSQLite bool) {
	t.Helper()
	stopped := rolloutName("2026-09-20T08-00-00", codexSessionA)
	writeRollout(t, home, "2026/09/20", stopped, sessionMeta(codexSessionA, "/workspace/user/api", "codex-tui"))
	oldID := "01a0e2bd-ce26-7d81-a280-90c4de0d0046"
	old := writeRollout(t, home, "2026/09/01", rolloutName("2026-09-01T08-00-00", oldID),
		sessionMeta(oldID, "/old", "codex-tui"))
	longAgo := time.Now().Add(-10 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(old, longAgo, longAgo))
	writeRollout(t, home, "2026", rolloutName("2026-09-01T08-00-00", codexSessionA),
		sessionMeta(codexSessionA, "/wrong-depth", "codex-tui"))

	live = rolloutName("2026-09-27T11-57-03", codexSessionB)
	livePath = writeRollout(t, home, "2026/09/27", live,
		sessionMeta(codexSessionB, "/workspace/user/web", "codex-tui"),
		`{"timestamp":"2026-09-27T11:59:50.000Z","ordinal":60,"type":"event_msg",`+
			`"payload":{"type":"task_started","turn_id":"t1"}}`,
		`{"timestamp":"2026-09-27T11:59:52.794Z","ordinal":67,"type":"response_item",`+
			`"payload":{"type":"function_call","id":"fc_1","name":"request_user_input","arguments":"{}"}}`,
		`{"timestamp":"2026-09-27T11:59:52.796Z","ordinal":68,"type":"token_usage_record","payload":{"thread_id":"x"}}`,
	)
	sqlite, err := exec.LookPath("sqlite3")
	if err != nil {
		return live, livePath, false
	}
	db := filepath.Join(home, ".codex", "thread_history_1.sqlite")
	out, err := exec.Command(sqlite, db, //nolint:gosec // this test's own database
		"create table thread_turns (thread_id text, turn_id text, rollout_ordinal integer, status text, "+
			"started_at integer);"+
			"insert into thread_turns values ('"+codexSessionB+"', 'old', 1, 'completed', 100);"+
			"insert into thread_turns values ('"+codexSessionB+"', 't1', 60, 'inProgress', 1790510390);").CombinedOutput()
	require.NoError(t, err, string(out))
	return live, livePath, true
}

// The test binary is the stand-in codex process: its executable, not a
// symlink that resolves to sh, is named codex. The environment variable is
// set only for that stand-in copy, never for the test run itself.
func init() {
	if os.Getenv("PANEMUX_TASKS_TEST_CODEX_STANDIN") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

// standInCodexExecutable links the test binary into a temporary directory as
// codex, copying it only when the temporary directory is on another filesystem.
func standInCodexExecutable(t *testing.T) string {
	t.Helper()
	source, err := os.Executable()
	require.NoError(t, err)
	fake := filepath.Join(t.TempDir(), "codex")
	if linkErr := os.Link(source, fake); linkErr == nil {
		return fake
	}
	binary, err := os.ReadFile(source) //nolint:gosec // the running test binary itself
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(fake, binary, 0o700)) //nolint:gosec // G306: an executable fixture
	return fake
}

// startStandInCodex starts a process whose executable is named codex, holding
// path open on an inherited descriptor, and returns its PID.
func startStandInCodex(t *testing.T, path string) int {
	t.Helper()
	rollout, err := os.OpenFile(path, os.O_RDWR, 0)
	require.NoError(t, err)
	defer func() { _ = rollout.Close() }()
	cmd := exec.Command(standInCodexExecutable(t)) //nolint:gosec // test stand-in
	cmd.Env = append(os.Environ(), "PANEMUX_TASKS_TEST_CODEX_STANDIN=1")
	cmd.ExtraFiles = []*os.File{rollout}
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd.Process.Pid
}

// The script run for real: stopped rollouts come from ~/.codex/sessions, and
// the rollout a running `codex` holds open is found through its descriptors
// (/proc/<pid>/fd, or lsof), with the last turn event and response item of
// its tail and, where sqlite3 is installed, its newest thread_turns row.
//
//efficacy:exempt isolates ps probe to stand-in PID (issue #408); open-rollout reading predates branch
func TestRunLocal_CollectScriptReadsCodexRollouts(t *testing.T) {
	testcap.RequirePS(t)
	home := t.TempDir()
	homedir.SetForTest(t, home)
	live, livePath, withSQLite := writeCodexHome(t, home)
	pid := startStandInCodex(t, livePath)
	isolateHostProcessesToPIDs(t, pid)

	var raw rawSnapshot
	require.Eventually(t, func() bool {
		out, err := runLocal(context.Background(), collectScript)
		require.NoError(t, err)
		raw, err = parseCollectOutput(out, collectPlan.full)
		require.NoError(t, err)
		return len(codexOf(raw).Open) > 0
	}, 5*time.Second, 50*time.Millisecond, "the rollout the stand-in holds open is found")

	var held codexOpenRollout
	for _, o := range codexOf(raw).Open {
		if o.PID == pid {
			held = o
		}
	}
	assert.Equal(t, codexSessionB, held.Rollout.SessionID)
	assert.Equal(t, live, held.File)
	assert.Equal(t, "/workspace/user/web", held.Rollout.CWD, "the session_meta's own cwd, not one quoted inside it")
	assert.GreaterOrEqual(t, held.Elapsed, int64(0))
	assert.Contains(t, codexOf(raw).Ages, pid)
	assert.Equal(t, "task_started", held.Turn.Event)
	assert.Equal(t, "function_call", held.Turn.LastItem)
	assert.Equal(t, "request_user_input", held.Turn.LastItemName, "the token_usage_record after the call is skipped")
	if withSQLite {
		assert.Equal(t, "inProgress", held.Turn.DBStatus, "the newest turn by rollout_ordinal")
		assert.Equal(t, int64(1790510390), held.Turn.DBStartedAt)
	}

	byID := map[string]codexRollout{}
	for _, r := range codexOf(raw).Rollouts {
		byID[r.SessionID] = r
	}
	assert.Len(t, byID, 2, "rollouts older than 7 days or at another depth are not listed: %+v", codexOf(raw).Rollouts)
	stopped := byID[codexSessionA]
	assert.Equal(t, "/workspace/user/api", stopped.CWD)
	assert.Equal(t, "codex-tui", stopped.Originator)
	assert.InDelta(t, time.Now().Unix(), stopped.ModTime, 60)
	assert.Positive(t, stopped.Size)
	assert.Equal(t, "codex-tui", byID[codexSessionB].Originator)
}

// A process-controlled open-rollout path containing a newline is not a
// candidate at all. Without the filter the embedded newline makes the shell's
// line-oriented pipeline treat the valid-looking prefix as the rollout this
// process holds open, so the wrong file is read and emitted.
func TestRunLocal_CodexOpenRolloutControlPathIsDropped(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the raw /proc fd symlink target is Linux-specific")
	}
	home := t.TempDir()
	homedir.SetForTest(t, home)
	name := rolloutName("2026-09-27T11-57-03", codexSessionB)
	validPath := writeRollout(t, home, "2026/09/27", name,
		sessionMeta(codexSessionB, "/workspace/user/web", codexOriginatorTUI),
		`{"timestamp":"2026-09-27T11:59:50.000Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`,
	)
	controlledPath := validPath + "\n::end\nforged.jsonl"
	require.NoError(t, os.WriteFile(controlledPath, []byte("{}\n"), 0o600))
	pid := startStandInCodex(t, controlledPath)
	isolateHostProcessesToPIDs(t, pid)

	out, err := runLocal(context.Background(), attentionScript)
	require.NoError(t, err)
	raw, err := parseCollectOutput(out, collectPlan.live)
	require.NoError(t, err)

	assert.NotContains(t, string(out), validPath, "the newline-bearing fd target must not be truncated into a rollout row")
	for _, open := range codexOf(raw).Open {
		assert.NotEqual(t, pid, open.PID)
	}
}

// The 100 rollouts the script lists are the newest of the TUI's: newer
// ones codex exec wrote, however many, do not push them out.
//
//efficacy:exempt isolates the test from unrelated host processes (issue #408); rollout listing predates this branch
func TestRunLocal_CollectScriptListsTheTUIsRolloutsPastNewerOnes(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	isolateEmptyProcesses(t)
	tui := writeRollout(t, home, "2026/09/28", rolloutName("2026-09-28T01-00-00", codexSessionA),
		sessionMeta(codexSessionA, "/workspace/user/api", codexOriginatorTUI))
	twoHoursAgo := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(tui, twoHoursAgo, twoHoursAgo))
	for i := 0; i < 101; i++ {
		id := fmt.Sprintf("01a0e2b9-d054-7cc2-9278-%012d", i)
		writeRollout(t, home, "2026/09/28", rolloutName("2026-09-28T02-00-00", id), sessionMeta(id, "/w", "codex_exec"))
	}

	out, err := runLocal(context.Background(), collectScript)
	require.NoError(t, err)
	raw, err := parseCollectOutput(out, collectPlan.full)
	require.NoError(t, err)

	require.Len(t, codexOf(raw).Rollouts, 1, "only the TUI's rollouts are listed")
	assert.Equal(t, codexSessionA, codexOf(raw).Rollouts[0].SessionID)
}

func installFakeMacOSCodexOpenTools(t *testing.T, openLog, rolloutA, rolloutA2, rolloutB string) {
	t.Helper()
	bin := t.TempDir()
	fakePS := `#!/bin/sh
case "$*" in
"-U "*" -o pid=,etime=,command=")
	printf '201 01:05 /usr/local/bin/codex\n'
	printf '202 02:10 /usr/local/bin/codex\n'
	printf '203 00:30 /usr/local/bin/codex\n'
	printf '204 00:10 /bin/zsh\n'
	;;
"-U "*" -o pid=,ppid=,command=")
	printf '201 1 /usr/local/bin/codex\n'
	printf '202 1 /usr/local/bin/codex\n'
	printf '203 1 /usr/local/bin/codex\n'
	;;
"-U "*" -o pid=,command=")
	printf '201 /usr/local/bin/codex\n'
	printf '202 /usr/local/bin/codex\n'
	printf '203 /usr/local/bin/codex\n'
	;;
esac
`
	fakeLsof := `#!/bin/sh
for arg in "$@"; do
	if [ "$arg" = "cwd" ]; then
		exit 0
	fi
done
printf '%s\n' "$*" >> '` + openLog + `'
printf 'p201\nf0\nn/dev/ttys001\nf3\nn%s\nf4\nn%s\n' '` + rolloutA + `' '` + rolloutA2 + `'
printf 'p202\nf3\nn%s\n' '` + rolloutB + `'
printf 'p203\nf0\nn/dev/ttys002\n'
`
	writeExecutable(t, filepath.Join(bin, "ps"), fakePS)
	writeExecutable(t, filepath.Join(bin, "lsof"), fakeLsof)
	writeExecutable(t, filepath.Join(bin, "uname"), "#!/bin/sh\necho Darwin\n")
	writeExecutable(t, filepath.Join(bin, "tmux"), "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// On macOS, codex/open probes every live codex process in one lsof call with
// -n -P -Fpn rather than spawning lsof per PID (issue #408), preserving spaces
// in rollout paths and multiple rollouts held by one PID.
func TestRunLocal_CollectScriptBatchesLsofForCodexOpenOnMacOS(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home with spaces")
	homedir.SetForTest(t, home)

	codexSessionC := "01a0e2bd-ce26-7d81-a280-90c4de0d0099"
	rolloutA := writeRollout(t, home, "2026/09/27", rolloutName("2026-09-27T11-57-03", codexSessionA),
		sessionMeta(codexSessionA, "/workspace/user/api", codexOriginatorTUI),
		`{"timestamp":"2026-09-27T11:59:50.000Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`,
	)
	rolloutA2 := writeRollout(t, home, "2026/09/27", rolloutName("2026-09-27T12-05-00", codexSessionC),
		sessionMeta(codexSessionC, "/workspace/user/api", codexOriginatorTUI),
		`{"timestamp":"2026-09-27T12:06:00.000Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t3"}}`,
	)
	rolloutB := writeRollout(t, home, "2026/09/27", rolloutName("2026-09-27T12-00-00", codexSessionB),
		sessionMeta(codexSessionB, "/workspace/user/web", codexOriginatorTUI),
		`{"timestamp":"2026-09-27T12:01:00.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t2"}}`,
	)

	openLog := filepath.Join(t.TempDir(), "lsof-open.log")
	installFakeMacOSCodexOpenTools(t, openLog, rolloutA, rolloutA2, rolloutB)

	out, err := runLocal(context.Background(), attentionScript)
	require.NoError(t, err)
	raw, err := parseCollectOutput(out, collectPlan.live)
	require.NoError(t, err)

	callsRaw, err := os.ReadFile(openLog)
	require.NoError(t, err)
	calls := strings.Split(strings.TrimSpace(string(callsRaw)), "\n")
	require.Len(t, calls, 1, "codex/open invokes lsof once for all codex PIDs: %v", calls)
	assert.Equal(t, "-n -P -p 201,202,203 -Fpn", calls[0])

	assert.Equal(t, map[int]int64{201: 65, 202: 130, 203: 30}, codexOf(raw).Ages)
	bySession := map[string]codexOpenRollout{}
	for _, o := range codexOf(raw).Open {
		bySession[o.Rollout.SessionID] = o
	}
	require.Len(t, bySession, 3)
	assert.Equal(t, 201, bySession[codexSessionA].PID)
	assert.Equal(t, int64(65), bySession[codexSessionA].Elapsed)
	assert.Equal(t, "/workspace/user/api", bySession[codexSessionA].Rollout.CWD)
	assert.Equal(t, "task_started", bySession[codexSessionA].Turn.Event)

	assert.Equal(t, 201, bySession[codexSessionC].PID)
	assert.Equal(t, int64(65), bySession[codexSessionC].Elapsed)

	assert.Equal(t, 202, bySession[codexSessionB].PID)
	assert.Equal(t, int64(130), bySession[codexSessionB].Elapsed)
	assert.Equal(t, "/workspace/user/web", bySession[codexSessionB].Rollout.CWD)
	assert.Equal(t, "task_complete", bySession[codexSessionB].Turn.Event)
}

// lsof never emits the raw newline of a file name: it emits the two
// characters `\n`. That printable representation still names a logical path
// with a control character, so the codex/open probe drops it rather than
// treating the escaped form as a safe rollout path.
func TestRunLocal_CodexOpenLsofEncodedControlPathIsDropped(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	rolloutA := writeRollout(t, home, "2026/09/27", rolloutName("2026-09-27T11-57-03", codexSessionA),
		sessionMeta(codexSessionA, "/workspace/user/api", codexOriginatorTUI))
	rolloutA2 := writeRollout(t, home, "2026/09/27", rolloutName("2026-09-27T12-05-00", codexSessionA),
		sessionMeta(codexSessionA, "/workspace/user/api", codexOriginatorTUI))
	encoded := writeRollout(t, home, "2026/09/27", `rollout-control\nforged.jsonl`,
		sessionMeta(codexSessionB, "/workspace/user/web", codexOriginatorTUI))

	openLog := filepath.Join(t.TempDir(), "lsof-open.log")
	installFakeMacOSCodexOpenTools(t, openLog, rolloutA, rolloutA2, encoded)

	out, err := runLocal(context.Background(), attentionScript)
	require.NoError(t, err)
	_, err = parseCollectOutput(out, collectPlan.live)
	require.NoError(t, err)
	assert.NotContains(t, string(out), encoded)
}
