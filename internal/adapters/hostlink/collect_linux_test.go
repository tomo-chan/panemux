//go:build linux

package hostlink

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"panemux/internal/agent"
)

func init() {
	if os.Getenv("PANEMUX_LINUX_HOLDER") == "1" {
		for {
			time.Sleep(time.Hour)
		}
	}
}

type linuxCollectCase struct {
	out                string
	paths              []string
	fdReadlinkLaunches int
}

func TestLinuxCollectScriptKeepsMetadataBehindGNUHeaders(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is unavailable for the fd-holding fixture")
	}
	base := runLinuxCollectCase(t, 5)

	rows := strings.Join(collectSectionLines(base.out, "codex/open"), "\n")
	for _, want := range []string{
		"task_started",
		`"type":"response_item"`,
		`"cwd":"/workspace/user/project"`,
		`"originator":"codex-tui"`,
		"/27-é/rollout-",
		"home '日%\\ dir",
	} {
		if !strings.Contains(rows, want) {
			t.Fatalf("Linux codex/open rows do not contain %s:\n%s", want, rows)
		}
	}
}

func TestLinuxCollectScriptDegradesOnlyTheUnreadableMiddleRollout(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read the mode-000 rollout fixture, so it cannot reproduce an unreadable rollout")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is unavailable for the fd-holding fixture")
	}
	base := runLinuxCollectCaseWithMutation(t, 3, func(paths []string) {
		if err := os.Chmod(paths[1], 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Chmod(paths[1], 0o600); err != nil {
				t.Errorf("restore unreadable fixture permissions: %v", err)
			}
		})
	})
	assertOnlyMiddleRolloutMetadataDegraded(t, base.out, base.paths)
}

func TestLinuxCollectScriptDoesNotScaleFDReadlinksWithRollouts(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is unavailable for the fd-holding fixture")
	}
	if !supportsBatchedReadlinkZero() {
		t.Skip("multi-file readlink -z is unavailable")
	}
	base := runLinuxCollectCase(t, 5)
	many := runLinuxCollectCase(t, 20)
	if base.fdReadlinkLaunches != 1 || many.fdReadlinkLaunches != 1 {
		t.Fatalf("fd readlink launches = %d for 5 rollouts and %d for 20, want one batched launch each",
			base.fdReadlinkLaunches, many.fdReadlinkLaunches)
	}
}

func supportsBatchedReadlinkZero() bool {
	cmd := exec.Command("readlink", "-z", "/proc/self/exe", "/proc/self/exe") //nolint:gosec // fixed probe
	out, err := cmd.Output()
	return err == nil && bytes.Count(out, []byte{0}) == 2
}

type linuxCollectFixtureDirs struct {
	caseDir  string
	home     string
	binDir   string
	countDir string
}

func runLinuxCollectCase(t *testing.T, rollouts int) linuxCollectCase {
	t.Helper()
	return runLinuxCollectCaseWithMutation(t, rollouts, nil)
}

func runLinuxCollectCaseWithMutation(
	t *testing.T, rollouts int, mutate func([]string),
) linuxCollectCase {
	t.Helper()
	fixture := newLinuxCollectFixtureDirs(t, rollouts)
	paths := writeLinuxRollouts(t, fixture.home, rollouts)
	helper := writeLinuxHolder(t, fixture.binDir)
	stopHolder := startLinuxHolder(t, fixture.caseDir, helper, paths)
	defer stopHolder()
	if mutate != nil {
		mutate(paths)
	}
	countLog := filepath.Join(fixture.caseDir, "commands.log")
	writeLinuxReadlinkCounter(t, fixture.countDir, countLog)
	out := runLinuxCollectScript(t, fixture.home, fixture.countDir, countLog)
	return linuxCollectCase{out: out, paths: paths, fdReadlinkLaunches: countFDReadlinkLaunches(t, countLog)}
}

func newLinuxCollectFixtureDirs(t *testing.T, rollouts int) linuxCollectFixtureDirs {
	t.Helper()
	wd, wdErr := os.Getwd()
	if wdErr != nil {
		t.Fatal(wdErr)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	caseDir := filepath.Join(root, ".cache", "collect-linux-test",
		"r"+strconv.Itoa(rollouts)+"-"+strconv.Itoa(os.Getpid())+"-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	fixture := linuxCollectFixtureDirs{
		caseDir:  caseDir,
		home:     filepath.Join(caseDir, "home '日%\\ dir"),
		binDir:   filepath.Join(caseDir, "bin"),
		countDir: filepath.Join(caseDir, "count-bin"),
	}
	for _, dir := range []string{fixture.home, fixture.binDir, fixture.countDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return fixture
}

func writeLinuxHolder(t *testing.T, binDir string) string {
	t.Helper()
	helper := filepath.Join(binDir, "codex")
	self, selfErr := os.Executable()
	if selfErr != nil {
		t.Fatal(selfErr)
	}
	toolBytes, readErr := os.ReadFile(self) //nolint:gosec // the test copies its own Linux binary as the holder
	if readErr != nil {
		t.Fatal(readErr)
	}
	if err := os.WriteFile(helper, toolBytes, 0o700); err != nil { //nolint:gosec // executable fixture
		t.Fatal(err)
	}
	return helper
}

func startLinuxHolder(t *testing.T, caseDir, helper string, paths []string) func() {
	t.Helper()
	var launcher strings.Builder
	for i, path := range paths {
		fmt.Fprintf(&launcher, "exec %d<%s\n", i+3, shellQuoteBench(path))
	}
	fmt.Fprintf(&launcher, "exec %s\n", shellQuoteBench(helper))
	launcherPath := filepath.Join(caseDir, "launch.sh")
	//nolint:gosec // G306: executable test fixture
	if err := os.WriteFile(launcherPath, []byte(launcher.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	holderLogPath := filepath.Join(caseDir, "holder.log")
	holderLog, logErr := os.Create(holderLogPath) //nolint:gosec // test-owned diagnostics
	if logErr != nil {
		t.Fatal(logErr)
	}
	defer holderLog.Close()
	hold := exec.Command("bash", launcherPath) //nolint:gosec // the test wrote the fixed launcher
	hold.Env = append(os.Environ(), "PANEMUX_LINUX_HOLDER=1")
	hold.Stdout = holderLog
	hold.Stderr = holderLog
	if err := hold.Start(); err != nil {
		t.Fatal(err)
	}
	waitForLinuxFixtureExec(t, hold.Process.Pid, helper, len(paths)+3, holderLogPath)
	return func() {
		_ = hold.Process.Kill()
		_ = hold.Wait()
	}
}

func writeLinuxReadlinkCounter(t *testing.T, countDir, countLog string) {
	t.Helper()
	realReadlink, lookErr := exec.LookPath("readlink")
	if lookErr != nil {
		t.Skip("readlink is unavailable")
	}
	wrapper := `#!/bin/sh
printf 'readlink' >> "$PANEMUX_LINUX_COUNT_LOG"
for arg do printf '\t%s' "$arg" >> "$PANEMUX_LINUX_COUNT_LOG"; done
printf '\n' >> "$PANEMUX_LINUX_COUNT_LOG"
exec ` + shellQuoteBench(realReadlink) + ` "$@"
`
	wrapperPath := filepath.Join(countDir, "readlink")
	if err := os.WriteFile(wrapperPath, []byte(wrapper), 0o700); err != nil { //nolint:gosec // executable fixture
		t.Fatal(err)
	}
	if err := os.WriteFile(countLog, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func runLinuxCollectScript(t *testing.T, home, countDir, countLog string) string {
	t.Helper()
	plans := mustComposeCollect(agent.Registrations())
	cmd := exec.Command("sh", "-s", "--") //nolint:gosec // the collection contract fixes the shell to sh
	cmd.Stdin = strings.NewReader(plans.live.script)
	cmd.Env = append(os.Environ(),
		"HOME="+home,
		"PATH="+countDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"PANEMUX_LINUX_COUNT_LOG="+countLog,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run Linux collect script: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "::end\n") {
		t.Fatalf("Linux collect output did not complete:\n%s", out)
	}
	return string(out)
}

func countFDReadlinkLaunches(t *testing.T, countLog string) int {
	t.Helper()
	log, err := os.ReadFile(countLog) //nolint:gosec // test-owned count log
	if err != nil {
		t.Fatal(err)
	}
	launches := 0
	for _, line := range strings.Split(strings.TrimSpace(string(log)), "\n") {
		if strings.Contains(line, "/fd/") {
			launches++
		}
	}
	return launches
}

func writeLinuxRollouts(t *testing.T, home string, count int) []string {
	t.Helper()
	dir := filepath.Join(home, ".codex", "sessions", "2026", "09", "27-é")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 0, count)
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("01a0e2b9-d054-7cc2-9278-%012d", i)
		name := fmt.Sprintf("rollout-2026-09-27T11-%02d-00-%s.jsonl", i, id)
		path := filepath.Join(dir, name)
		meta := `{"timestamp":"2026-09-27T11:57:20.745Z","type":"session_meta","payload":{"id":"` + id +
			`","cwd":"/workspace/user/project","originator":"codex-tui","cli_version":"0.157.0"}}`
		event := `{"timestamp":"2026-09-27T11:59:50.000Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t` +
			strconv.Itoa(i) + `"}}`
		response := `{"timestamp":"2026-09-27T11:59:52.794Z","type":"response_item","payload":` +
			`{"type":"function_call","name":"request_user_input","arguments":"{}"}}`
		if err := os.WriteFile(path, []byte(strings.Join([]string{meta, event, response}, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	return paths
}

func waitForLinuxFixtureExec(t *testing.T, pid int, helper string, fds int, holderLogPath string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	last := "no /proc snapshot"
	for time.Now().Before(deadline) {
		exe, exeErr := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
		entries, fdErr := os.ReadDir("/proc/" + strconv.Itoa(pid) + "/fd")
		last = fmt.Sprintf("exe=%q exe_err=%v fd_count=%d fd_err=%v", exe, exeErr, len(entries), fdErr)
		if exeErr == nil && exe == helper && fdErr == nil && len(entries) >= fds {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	holderOutput, _ := os.ReadFile(holderLogPath) //nolint:gosec // test-owned diagnostics
	t.Fatalf("fixture process %d did not exec %s with %d fds: %s; holder output: %s",
		pid, helper, fds, last, holderOutput)
}
