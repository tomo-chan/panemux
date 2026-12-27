package hostlink

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"panemux/internal/agent"
)

type collectBenchCase struct {
	processes int
	rollouts  int
}

type collectBenchFixture struct {
	shell      string
	home       string
	fakeBin    string
	wrapBin    string
	countLog   string
	basePath   string
	rolloutIDs []string
}

// BenchmarkCollectionHostScript measures the fixed live collection script
// against a synthetic process table and synthetic Codex rollouts. It uses a
// fake uname/ps/lsof so both the process count and open rollout count are
// controlled and the real home directory is never read. There is deliberately
// no threshold: make bench reports the shape for regression analysis.
func BenchmarkCollectionHostScript(b *testing.B) {
	plans := mustComposeCollect(agent.Registrations())
	cases := []collectBenchCase{
		{processes: 10, rollouts: 0},
		{processes: 10, rollouts: 5},
		{processes: 10, rollouts: 20},
		{processes: 100, rollouts: 5},
		{processes: 900, rollouts: 5},
	}
	for _, tc := range cases {
		name := "processes=" + strconv.Itoa(tc.processes) + "/rollouts=" + strconv.Itoa(tc.rollouts)
		b.Run(name, func(b *testing.B) {
			fixture := newCollectBenchFixture(b, tc)
			counts := fixture.countExternalCommands(b, plans.live.script)
			total := 0
			for _, count := range counts {
				total += count
			}
			var cpu time.Duration
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				one, err := fixture.run(plans.live.script, false)
				if err != nil {
					b.Fatal(err)
				}
				cpu += one
			}
			b.StopTimer()
			b.ReportMetric(float64(cpu.Microseconds())/1000/float64(b.N), "msCPU/op")
			b.ReportMetric(float64(total), "execs/op")
			for _, name := range []string{"ps", "readlink", "stat", "sqlite3", "tail", "awk", "head", "grep"} {
				b.ReportMetric(float64(counts[name]), name+"/op")
			}
		})
	}
}

func newCollectBenchFixture(b testing.TB, tc collectBenchCase) *collectBenchFixture {
	b.Helper()
	wd, err := os.Getwd()
	if err != nil {
		b.Fatal(err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	caseName := "p" + strconv.Itoa(tc.processes) + "-r" + strconv.Itoa(tc.rollouts)
	base := filepath.Join(root, ".cache", "collect-bench", caseName)
	home := filepath.Join(base, "home dir")
	fakeBin := filepath.Join(base, "fake-bin")
	wrapBin := filepath.Join(base, "wrap-bin")
	for _, dir := range []string{home, fakeBin, wrapBin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			b.Fatal(err)
		}
	}
	fixture := &collectBenchFixture{
		shell: "sh", home: home, fakeBin: fakeBin, wrapBin: wrapBin,
		countLog: filepath.Join(base, "commands.log"),
		basePath: os.Getenv("PATH"),
	}
	codexPids := []int{}
	if tc.rollouts > 0 {
		codexPids = []int{1001, 1002}
	}
	rolloutPaths := fixture.writeRollouts(b, tc.rollouts)
	fixture.writeFakeProcessTools(b, tc.processes, codexPids, rolloutPaths)
	copyCollectBenchTool(b, buildCollectBenchTool(b, root), fakeBin)
	fixture.writeCountWrappers(b)
	return fixture
}

func (f *collectBenchFixture) writeRollouts(b testing.TB, count int) []string {
	b.Helper()
	dir := filepath.Join(f.home, ".codex", "sessions", "2026", "09", "27")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		b.Fatal(err)
	}
	paths := make([]string, 0, count)
	inserts := strings.Builder{}
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("01a0e2b9-d054-7cc2-9278-%012d", i)
		f.rolloutIDs = append(f.rolloutIDs, id)
		name := fmt.Sprintf("rollout-2026-09-27T11-%02d-00-%s.jsonl", i, id)
		path := filepath.Join(dir, name)
		body := strings.Join([]string{
			`{"timestamp":"2026-09-27T11:57:20.745Z","type":"session_meta","payload":{"id":"` + id + `","cwd":"/workspace/user/project","originator":"codex-tui","cli_version":"0.157.0"}}`,
			`{"timestamp":"2026-09-27T11:59:50.000Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t` + strconv.Itoa(i) + `"}}`,
			`{"timestamp":"2026-09-27T11:59:52.794Z","type":"response_item","payload":{"type":"function_call","name":"request_user_input","arguments":"{}"}}`,
		}, "\n") + "\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			b.Fatal(err)
		}
		fixedTime := time.Unix(1790510392, 0)
		if err := os.Chtimes(path, fixedTime, fixedTime); err != nil {
			b.Fatal(err)
		}
		paths = append(paths, path)
		inserts.WriteString("insert into thread_turns values ('" + id + "', 't" + strconv.Itoa(i) + "', 1, 'inProgress', 1790510390);")
	}
	if count == 0 {
		return paths
	}
	sqlite, err := exec.LookPath("sqlite3")
	if err == nil {
		db := filepath.Join(f.home, ".codex", "thread_history_1.sqlite")
		out, err := exec.Command(sqlite, db,
			"drop table if exists thread_turns; create table thread_turns (thread_id text, turn_id text, rollout_ordinal integer, status text, started_at integer);"+
				inserts.String()).CombinedOutput()
		if err != nil {
			b.Fatalf("create synthetic sqlite fixture: %v: %s", err, out)
		}
	}
	return paths
}

func shellQuoteBench(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func printfLines(lines []string) string {
	if len(lines) == 0 {
		return ":"
	}
	return "printf '%s\\n' " + shellQuoteBench(strings.Join(lines, "\n"))
}

var collectBenchToolOnce sync.Once
var collectBenchToolErr error

func buildCollectBenchTool(b testing.TB, root string) string {
	b.Helper()
	bin := filepath.Join(root, ".cache", "collect-bench", "tool", "collect-bench-tool")
	collectBenchToolOnce.Do(func() {
		cc, err := exec.LookPath("cc")
		if err != nil {
			collectBenchToolErr = err
			return
		}
		if err := os.MkdirAll(filepath.Dir(bin), 0o700); err != nil {
			collectBenchToolErr = err
			return
		}
		source := filepath.Join("testdata", "collect_bench_tool.c")
		out, err := exec.Command(cc, "-O2", "-Wall", "-Wextra", "-Werror", "-o", bin, source).CombinedOutput()
		if err != nil {
			collectBenchToolErr = fmt.Errorf("build collect benchmark helper: %w: %s", err, out)
		}
	})
	if collectBenchToolErr != nil {
		b.Skip(collectBenchToolErr)
	}
	return bin
}

func copyCollectBenchTool(b testing.TB, tool, dir string) {
	b.Helper()
	data, err := os.ReadFile(tool) //nolint:gosec // the benchmark helper this test built
	if err != nil {
		b.Fatal(err)
	}
	for _, name := range []string{"ps", "lsof", "uname", "tmux"} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o700); err != nil { //nolint:gosec // benchmark fixture executable
			b.Fatal(err)
		}
	}
}

func (f *collectBenchFixture) writeFakeProcessTools(b testing.TB, processes int, codexPids []int, rolloutPaths []string) {
	b.Helper()
	data := filepath.Join(filepath.Dir(f.fakeBin), "process-data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		b.Fatal(err)
	}
	writeData := func(name string, lines []string) {
		body := ""
		if len(lines) > 0 {
			body = strings.Join(lines, "\n") + "\n"
		}
		if err := os.WriteFile(filepath.Join(data, name), []byte(body), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	realCat, err := exec.LookPath("cat")
	if err != nil {
		b.Fatal(err)
	}
	realAwk, err := exec.LookPath("awk")
	if err != nil {
		b.Fatal(err)
	}

	codex := map[int]bool{}
	for _, pid := range codexPids {
		codex[pid] = true
	}
	var ppidRows, etimeRows, commandRows, pidRows, pidCommRows []string
	var perComm, perCommand, perFull []string
	for i := 0; i < processes; i++ {
		pid := 2000 + i
		command := "/usr/bin/sleep 30"
		if len(codexPids) > 0 && i < len(codexPids) {
			pid = codexPids[i]
			command = "/workspace/user/bin/codex"
		}
		pidText := strconv.Itoa(pid)
		ppidRows = append(ppidRows, pidText+" 1 "+command)
		etimeRows = append(etimeRows, pidText+" 01:05 "+command)
		commandRows = append(commandRows, pidText+" "+command)
		pidRows = append(pidRows, pidText)
		pidCommRows = append(pidCommRows, pidText+" "+command)
		perComm = append(perComm, pidText+" "+command)
		perCommand = append(perCommand, pidText+" "+command)
		perFull = append(perFull, pidText+" "+command+" PANEMUX_PANE_ID=pane-1 HOME=/workspace/user/home")
	}
	writeData("ps-ppid", ppidRows)
	writeData("ps-etime", etimeRows)
	writeData("ps-command", commandRows)
	writeData("ps-pids", pidRows)
	writeData("ps-comm", pidCommRows)
	writeData("ps-per-comm", perComm)
	writeData("ps-per-command", perCommand)
	writeData("ps-per-full", perFull)

	cat := shellQuoteBench(realCat)
	awk := shellQuoteBench(realAwk)
	ps := `#!/bin/sh
[ -z "${PANEMUX_COLLECT_BENCH_COUNT_LOG:-}" ] || printf 'ps\n' >> "$PANEMUX_COLLECT_BENCH_COUNT_LOG"
d=` + shellQuoteBench(data) + `
case "$*" in
"-U "*" -o pid=,ppid=,command=") exec ` + cat + ` "$d/ps-ppid" ;;
"-U "*" -o pid=,etime=,command=") exec ` + cat + ` "$d/ps-etime" ;;
"-U "*" -o pid=,command=") exec ` + cat + ` "$d/ps-command" ;;
"-U "*" -o pid=") exec ` + cat + ` "$d/ps-pids" ;;
"-U "*" -o pid=,comm=") exec ` + cat + ` "$d/ps-comm" ;;
"-p "*" -o comm=") exec ` + awk + ` -v pid="$2" '$1 == pid { sub(/^[^ ]+ /, ""); print }' "$d/ps-per-comm" ;;
"-p "*" -o command=") exec ` + awk + ` -v pid="$2" '$1 == pid { sub(/^[^ ]+ /, ""); print }' "$d/ps-per-command" ;;
"-E -p "*" -o command=") exec ` + awk + ` -v pid="$3" '$1 == pid { sub(/^[^ ]+ /, ""); print }' "$d/ps-per-full" ;;
esac
`
	writeBenchExecutable(b, filepath.Join(f.fakeBin, "ps"), ps)

	openByPID := map[int][]string{}
	for i, path := range rolloutPaths {
		pid := codexPids[i%len(codexPids)]
		openByPID[pid] = append(openByPID[pid], path)
	}
	var openRows, cwdRows []string
	for _, pid := range codexPids {
		if len(openByPID[pid]) > 0 {
			openRows = append(openRows, "p"+strconv.Itoa(pid))
			for _, path := range openByPID[pid] {
				openRows = append(openRows, "n"+path)
			}
		}
		cwdRows = append(cwdRows, "p"+strconv.Itoa(pid), "n/workspace/user/project")
	}
	writeData("lsof-open", openRows)
	writeData("lsof-cwd", cwdRows)
	lsof := `#!/bin/sh
[ -z "${PANEMUX_COLLECT_BENCH_COUNT_LOG:-}" ] || printf 'lsof\n' >> "$PANEMUX_COLLECT_BENCH_COUNT_LOG"
d=` + shellQuoteBench(data) + `
case "$*" in
*"-d cwd"*) exec ` + cat + ` "$d/lsof-cwd" ;;
*) exec ` + cat + ` "$d/lsof-open" ;;
esac
`
	writeBenchExecutable(b, filepath.Join(f.fakeBin, "lsof"), lsof)
	writeBenchExecutable(b, filepath.Join(f.fakeBin, "uname"), `#!/bin/sh
[ -z "${PANEMUX_COLLECT_BENCH_COUNT_LOG:-}" ] || printf 'uname\n' >> "$PANEMUX_COLLECT_BENCH_COUNT_LOG"
echo Darwin
`)
	writeBenchExecutable(b, filepath.Join(f.fakeBin, "tmux"), `#!/bin/sh
[ -z "${PANEMUX_COLLECT_BENCH_COUNT_LOG:-}" ] || printf 'tmux\n' >> "$PANEMUX_COLLECT_BENCH_COUNT_LOG"
exit 0
`)
}

func writeBenchExecutable(b testing.TB, path, script string) {
	b.Helper()
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil { //nolint:gosec // benchmark fixture executable
		b.Fatal(err)
	}
}

func (f *collectBenchFixture) writeCountWrappers(b testing.TB) {
	b.Helper()
	for _, name := range []string{
		"awk", "cat", "date", "dd", "find", "grep", "head", "id", "od", "readlink", "sort", "sqlite3", "stat", "tail", "tr",
	} {
		real, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		wrapper := `#!/bin/sh
printf '` + name + `\n' >> "$PANEMUX_COLLECT_BENCH_COUNT_LOG"
exec ` + shellQuoteBench(real) + ` "$@"
`
		writeBenchExecutable(b, filepath.Join(f.wrapBin, name), wrapper)
	}
}

func (f *collectBenchFixture) env(count bool) []string {
	path := f.fakeBin + string(os.PathListSeparator) + f.basePath
	if count {
		path = f.wrapBin + string(os.PathListSeparator) + path
	}
	env := append(os.Environ(), "HOME="+f.home, "PATH="+path, "PANEMUX_COLLECT_BENCH_DATA="+filepath.Join(filepath.Dir(f.fakeBin), "process-data"))
	if count {
		env = append(env, "PANEMUX_COLLECT_BENCH_COUNT_LOG="+f.countLog)
	}
	return env
}

func (f *collectBenchFixture) runOutput(script string, count bool) ([]byte, time.Duration, error) {
	cmd := exec.CommandContext(context.Background(), f.shell, "-s", "--")
	cmd.Stdin = strings.NewReader(script)
	cmd.Env = f.env(count)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, 0, fmt.Errorf("run collect benchmark script: %w: %s", err, stderr.String())
	}
	usage, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage)
	if !ok {
		return nil, 0, fmt.Errorf("process rusage is unavailable")
	}
	return out, time.Duration(usage.Utime.Nano() + usage.Stime.Nano()), nil
}

func (f *collectBenchFixture) run(script string, count bool) (time.Duration, error) {
	out, cpu, err := f.runOutput(script, count)
	if err != nil {
		return 0, err
	}
	if !strings.Contains(string(out), "::end\n") {
		return 0, fmt.Errorf("collect benchmark output did not complete")
	}
	return cpu, nil
}

func (f *collectBenchFixture) countExternalCommands(b testing.TB, script string) map[string]int {
	b.Helper()
	if err := os.WriteFile(f.countLog, nil, 0o600); err != nil {
		b.Fatal(err)
	}
	if _, err := f.run(script, true); err != nil {
		b.Fatal(err)
	}
	data, err := os.ReadFile(f.countLog)
	if err != nil {
		b.Fatal(err)
	}
	counts := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			counts[line]++
		}
	}
	return counts
}
