package urlopen

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"panemux/internal/cachedir"
)

// installShimForTest writes the shim script under dir/<name> so the test can
// run it exactly as a pane's shell would.
func installShimForTest(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	//nolint:gosec // G306: the fixture mirrors the executable shim panemux installs
	if err := os.WriteFile(path, []byte(browserShimScript), 0o755); err != nil {
		t.Fatalf("write shim: %v", err)
	}
	return path
}

// fakeOpener writes its arguments to argsFile, standing in for the real
// xdg-open/open the shim must fall through to.
func fakeOpener(t *testing.T, dir, name, argsFile string) {
	t.Helper()
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\n"
	//nolint:gosec // G306: a stand-in for the real opener has to be executable
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake opener: %v", err)
	}
}

type shimRun struct {
	ttyPath  string
	argsFile string
	exitCode int
}

func runShim(t *testing.T, shimPath, fallbackDir string, args ...string) shimRun {
	t.Helper()
	tmp := t.TempDir()
	run := shimRun{
		ttyPath:  filepath.Join(tmp, "tty"),
		argsFile: filepath.Join(tmp, "opener-args"),
	}
	if err := os.WriteFile(run.ttyPath, nil, 0o600); err != nil {
		t.Fatalf("seed tty file: %v", err)
	}

	cmd := exec.Command(shimPath, args...) //nolint:gosec // G204: fixed test fixture path
	cmd.Env = append(os.Environ(),
		"PANEMUX_SHIM_TTY="+run.ttyPath,
		"PANEMUX_SHIM_FALLBACK_PATH="+fallbackDir,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		var exitErr *exec.ExitError
		if !asExitError(err, &exitErr) {
			t.Fatalf("run shim: %v (output %q)", err, out)
		}
		run.exitCode = exitErr.ExitCode()
	}
	if len(out) != 0 {
		t.Fatalf("shim wrote to stdout/stderr: %q", out)
	}
	return run
}

func asExitError(err error, target **exec.ExitError) bool {
	if e, ok := err.(*exec.ExitError); ok { //nolint:errorlint // exact type is what the assertion needs
		*target = e
		return true
	}
	return false
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // G304: test-controlled path
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestBrowserShimEmitsOSCForHTTPURLs(t *testing.T) {
	dir := t.TempDir()
	shim := installShimForTest(t, dir, browserShimPrimaryName)
	fallbackDir := t.TempDir()

	for _, url := range []string{
		"https://example.com/auth?redirect_uri=http%3A%2F%2Flocalhost%3A8085%2Fcb",
		"http://localhost:8085/cb",
	} {
		t.Run(url, func(t *testing.T) {
			fakeOpener(t, fallbackDir, "xdg-open", filepath.Join(t.TempDir(), "unused"))
			run := runShim(t, shim, fallbackDir, url)

			if run.exitCode != 0 {
				t.Fatalf("exit code = %d, want 0", run.exitCode)
			}
			want := "\x1b]" + strconv.Itoa(BrowserOpenOSCIdent) + ";panemux-open;" + url + "\a"
			if got := readFileString(t, run.ttyPath); got != want {
				t.Fatalf("tty payload = %q, want %q", got, want)
			}
			if got := readFileString(t, run.argsFile); got != "" {
				t.Fatalf("shim fell through to the real opener: %q", got)
			}
		})
	}
}

func TestBrowserShimFallsThroughForNonHTTPArguments(t *testing.T) {
	dir := t.TempDir()
	shim := installShimForTest(t, dir, "xdg-open")
	fallbackDir := t.TempDir()

	cases := []struct {
		name string
		args []string
	}{
		{name: "local file", args: []string{"/tmp/sample-project/report.pdf"}},
		{name: "file scheme", args: []string{"file:///tmp/sample-project/index.html"}},
		{name: "javascript scheme", args: []string{"javascript:alert(1)"}},
		{name: "mail scheme", args: []string{"mailto:someone@example.com"}},
		{name: "flags before the url", args: []string{"-a", "Safari", "https://example.com/"}},
		{name: "no arguments", args: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			argsFile := filepath.Join(t.TempDir(), "opener-args")
			fakeOpener(t, fallbackDir, "xdg-open", argsFile)

			run := runShim(t, shim, fallbackDir, tc.args...)

			if run.exitCode != 0 {
				t.Fatalf("exit code = %d, want 0", run.exitCode)
			}
			if got := readFileString(t, run.ttyPath); got != "" {
				t.Fatalf("shim emitted an OSC for %v: %q", tc.args, got)
			}
			gotArgs := strings.Split(strings.TrimSuffix(readFileString(t, argsFile), "\n"), "\n")
			if len(tc.args) == 0 {
				return
			}
			if strings.Join(gotArgs, "|") != strings.Join(tc.args, "|") {
				t.Fatalf("real opener got %v, want %v", gotArgs, tc.args)
			}
		})
	}
}

func TestBrowserShimFallsThroughWhenNoTerminalIsAvailable(t *testing.T) {
	dir := t.TempDir()
	shim := installShimForTest(t, dir, browserShimPrimaryName)
	fallbackDir := t.TempDir()
	argsFile := filepath.Join(t.TempDir(), "opener-args")
	fakeOpener(t, fallbackDir, "xdg-open", argsFile)

	cmd := exec.Command(shim, "https://example.com/") //nolint:gosec // G204: fixed test fixture path
	cmd.Env = append(os.Environ(),
		"PANEMUX_SHIM_TTY="+filepath.Join(t.TempDir(), "missing-dir", "tty"),
		"PANEMUX_SHIM_FALLBACK_PATH="+fallbackDir,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run shim: %v (output %q)", err, out)
	}
	if len(out) != 0 {
		t.Fatalf("shim wrote to stdout/stderr: %q", out)
	}
	if got := readFileString(t, argsFile); !strings.Contains(got, "https://example.com/") {
		t.Fatalf("real opener args = %q, want the URL passed through", got)
	}
}

// Without this guard a shim reachable from its own fallback PATH would exec
// itself forever.
func TestBrowserShimDoesNotRecurseIntoItself(t *testing.T) {
	dir := t.TempDir()
	shim := installShimForTest(t, dir, "xdg-open")

	run := runShim(t, shim, dir, "/tmp/sample-project/report.pdf")

	if run.exitCode != 0 {
		t.Fatalf("exit code = %d, want 0", run.exitCode)
	}
}

func TestBrowserShimExitsQuietlyWhenNoRealOpenerExists(t *testing.T) {
	dir := t.TempDir()
	shim := installShimForTest(t, dir, browserShimPrimaryName)

	run := runShim(t, shim, t.TempDir(), "/tmp/sample-project/report.pdf")

	if run.exitCode != 0 {
		t.Fatalf("exit code = %d, want 0", run.exitCode)
	}
}

func withShimCacheDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cachedir.SetForTest(t, dir)
	return dir
}

// envValue returns the value a started process would see for key: os/exec
// deduplicates cmd.Env and keeps the last entry for a repeated name.
func envValue(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if name, value, ok := strings.Cut(env[i], "="); ok && name == key {
			return value, true
		}
	}
	return "", false
}

func TestInstallLocalBrowserShimWritesEveryOpenerName(t *testing.T) {
	cacheDir := withShimCacheDir(t)

	dir, err := installLocalBrowserShim()
	if err != nil {
		t.Fatalf("installLocalBrowserShim: %v", err)
	}
	if want := filepath.Join(cacheDir, "panemux", "bin"); dir != want {
		t.Fatalf("shim dir = %q, want %q", dir, want)
	}

	for _, name := range append([]string{browserShimPrimaryName}, browserShimAliases...) {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if info.Mode().Perm()&0o100 == 0 {
			t.Fatalf("%s mode = %v, want owner-executable", name, info.Mode().Perm())
		}
	}
}

func TestInstallLocalBrowserShimIsRepeatable(t *testing.T) {
	withShimCacheDir(t)

	first, err := installLocalBrowserShim()
	if err != nil {
		t.Fatalf("first install: %v", err)
	}
	second, err := installLocalBrowserShim()
	if err != nil {
		t.Fatalf("second install: %v", err)
	}
	if first != second {
		t.Fatalf("shim dir changed between installs: %q vs %q", first, second)
	}
	if got := readFileString(t, filepath.Join(second, browserShimPrimaryName)); got != browserShimScript {
		t.Fatal("second install did not leave the shim intact")
	}
}

func TestLocalBrowserShimEnvPointsAtTheShimAndKeepsTheOriginalPath(t *testing.T) {
	env := localBrowserShimEnv("/tmp/sample-project/bin", "/usr/bin:/bin")

	if got, _ := envValue(env, "BROWSER"); got != "/tmp/sample-project/bin/panemux-open" {
		t.Fatalf("BROWSER = %q", got)
	}
	if got, _ := envValue(env, "PATH"); got != "/tmp/sample-project/bin:/usr/bin:/bin" {
		t.Fatalf("PATH = %q", got)
	}
	if got, _ := envValue(env, "PANEMUX_SHIM_FALLBACK_PATH"); got != "/usr/bin:/bin" {
		t.Fatalf("PANEMUX_SHIM_FALLBACK_PATH = %q", got)
	}
}

func TestLocalBrowserShimEnvWithEmptyPath(t *testing.T) {
	env := localBrowserShimEnv("/tmp/sample-project/bin", "")

	if got, _ := envValue(env, "PATH"); got != "/tmp/sample-project/bin" {
		t.Fatalf("PATH = %q", got)
	}
}
func TestRemoteBrowserShimSetupClearsInheritedTmuxOptIn(t *testing.T) {
	script := remoteBrowserShimSetup() + `printf '%s' "$PANEMUX_SHIM_TMUX"`
	run := exec.Command("sh", "-c", script) //nolint:gosec // G204: generated setup under test
	run.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin", "PANEMUX_SHIM_TMUX=1"}
	if out, err := run.CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("ordinary SSH retained tmux opt-in: %v: %q", err, out)
	}
}

// The generated remote snippet is executed by a real shell here, because a
// string-equality assertion would not catch a quoting or ordering mistake
// that only a shell can reveal.
func TestRemoteBrowserShimSetupInstallsTheShimWhenRunByAShell(t *testing.T) {
	home := t.TempDir()
	script := remoteBrowserShimSetup() + `printf '%s\n%s\n' "$BROWSER" "$PATH"`

	cmd := exec.Command("sh", "-c", script) //nolint:gosec // G204: fixed, non-tainted script under test
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("run remote setup: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("output = %q, want BROWSER and PATH lines", out)
	}
	shimDir := filepath.Join(home, ".cache", "panemux", "bin")
	wantBrowser := filepath.Join(shimDir, browserShimPrimaryName)
	if lines[0] != wantBrowser {
		t.Fatalf("BROWSER = %q, want %q", lines[0], wantBrowser)
	}
	if lines[1] != shimDir+":/usr/bin:/bin" {
		t.Fatalf("PATH = %q, want the shim directory prepended", lines[1])
	}
	if got := readFileString(t, wantBrowser); got != browserShimScript {
		t.Fatal("installed remote shim content differs from the script")
	}
	for _, alias := range browserShimAliases {
		if _, err := os.Stat(filepath.Join(shimDir, alias)); err != nil {
			t.Fatalf("alias %s missing: %v", alias, err)
		}
	}
}

// A home directory the shim cannot be written into must not break the pane.
// HOME points below a regular file here, so mkdir fails for any user,
// including root in CI containers.
func TestRemoteBrowserShimSetupLeavesTheShellUsableWhenInstallFails(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	home := filepath.Join(blocker, "home")
	script := remoteBrowserShimSetup() + `printf '%s|%s\n' "${BROWSER:-unset}" "$PATH"`

	cmd := exec.Command("sh", "-c", script) //nolint:gosec // G204: fixed, non-tainted script under test
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("run remote setup: %v", err)
	}

	if got := strings.TrimSpace(string(out)); got != "unset|/usr/bin:/bin" {
		t.Fatalf("output = %q, want the environment left untouched", got)
	}
}
func TestBrowserShimTmuxPassthrough(t *testing.T) {
	for _, tc := range []struct {
		name, marker, tmux, pane string
		wrapped                  bool
	}{
		{"opted in tmux pane", "1", "private-socket,123,0", "%7", true},
		{"ordinary ssh", "", "", "", false},
		{"inherited tmux without opt in", "", "private-socket,123,0", "%7", false},
		{"marker without tmux", "1", "", "", false},
		{"missing pane cannot change another pane", "1", "private-socket,123,0", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			shim := installShimForTest(t, dir, browserShimPrimaryName)
			tty, calls := filepath.Join(dir, "tty"), filepath.Join(dir, "calls")
			stub := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + shellQuotePath(calls) + "\n"
			//nolint:gosec // G306: executable stand-in for tmux
			if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(stub), 0o755); err != nil {
				t.Fatal(err)
			}
			const url = "https://example.com/auth?redirect_uri=http%3A%2F%2Flocalhost%3A8085"
			run := exec.Command(shim, url) //nolint:gosec // G204: test fixture executable
			run.Env = []string{
				"PATH=" + dir + ":/usr/bin:/bin", "PANEMUX_SHIM_TTY=" + tty,
				"PANEMUX_SHIM_TMUX=" + tc.marker, "TMUX=" + tc.tmux, "TMUX_PANE=" + tc.pane,
			}
			if out, err := run.CombinedOutput(); err != nil || len(out) > 0 {
				t.Fatalf("shim failed: %v: %s", err, out)
			}
			osc := "\x1b]7373;panemux-open;https://example.com/auth?redirect_uri=http%3A%2F%2Flocalhost%3A8085\a"
			wantCalls := ""
			if tc.wrapped {
				osc = "\x1bPtmux;\x1b" + osc + "\x1b\\"
				wantCalls = "set-option\n-p\n-t\n%7\nallow-passthrough\non\n"
			}
			if got := readFileString(t, tty); got != osc {
				t.Fatalf("notification bytes = %q, want %q", got, osc)
			}
			if got := readFileString(t, calls); got != wantCalls {
				t.Fatalf("tmux option scope = %q, want %q", got, wantCalls)
			}
		})
	}
}

func shellQuotePath(path string) string {
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

func TestInstallLocalBrowserShimReportsADirectoryCreationFailure(t *testing.T) {
	cacheDir := withShimCacheDir(t)
	if err := os.WriteFile(filepath.Join(cacheDir, "panemux"), []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("seed blocking file: %v", err)
	}

	_, err := installLocalBrowserShim()
	if err == nil || !strings.Contains(err.Error(), "creating shim directory") {
		t.Fatalf("installLocalBrowserShim error = %v, want a directory creation failure", err)
	}
}

func TestInstallLocalBrowserShimReportsWriteFailures(t *testing.T) {
	for _, name := range []string{browserShimPrimaryName, browserShimAliases[0]} {
		t.Run(name, func(t *testing.T) {
			cacheDir := withShimCacheDir(t)
			binDir := filepath.Join(cacheDir, "panemux", "bin")
			if err := os.MkdirAll(filepath.Join(binDir, name), 0o700); err != nil {
				t.Fatalf("seed blocking directory: %v", err)
			}

			_, err := installLocalBrowserShim()
			if err == nil || !strings.Contains(err.Error(), "writing browser shim") {
				t.Fatalf("installLocalBrowserShim error = %v, want a shim write failure", err)
			}
		})
	}
}
