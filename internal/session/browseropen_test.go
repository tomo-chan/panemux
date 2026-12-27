package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"panemux/internal/cachedir"
	"panemux/internal/preview/urlopen"
	"panemux/internal/testcap"
)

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

func withShimCacheDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	cachedir.SetForTest(t, dir)
	return dir
}

func withBrowserShimEnabled(t *testing.T, enabled bool) {
	t.Helper()
	previous := currentEnvironmentCustomizer()
	SetEnvironmentCustomizer(urlopen.NewBrowserShim(enabled))
	t.Cleanup(func() { SetEnvironmentCustomizer(previous) })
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
func TestNewLocalExportsTheBrowserShim(t *testing.T) {
	testcap.RequirePTY(t)
	withBrowserShimEnabled(t, true)
	cacheDir := withShimCacheDir(t)

	sess, err := NewLocal("shim-pane", "/bin/sh", "", "shim")
	if err != nil {
		t.Fatalf("NewLocal: %v", err)
	}
	defer sess.Close()

	shimDir := filepath.Join(cacheDir, "panemux", "bin")
	browser, ok := envValue(sess.cmd.Env, "BROWSER")
	if !ok || browser != filepath.Join(shimDir, "panemux-open") {
		t.Fatalf("BROWSER = %q, want the installed shim", browser)
	}
	path, _ := envValue(sess.cmd.Env, "PATH")
	if !strings.HasPrefix(path, shimDir+string(os.PathListSeparator)) && path != shimDir {
		t.Fatalf("PATH = %q, want the shim directory first", path)
	}
}

func TestNewLocalClearsInheritedTmuxBrowserOptIn(t *testing.T) {
	testcap.RequirePTY(t)
	for _, tc := range []struct {
		name                 string
		enabled, failInstall bool
	}{
		{"enabled", true, false}, {"disabled", false, false}, {"failed install", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withBrowserShimEnabled(t, tc.enabled)
			withShimCacheDir(t)
			if tc.failInstall {
				cachedir.SetFailingForTest(t, os.ErrPermission)
			}
			t.Setenv("PANEMUX_SHIM_TMUX", "1")
			t.Setenv("TMUX", "private-socket,123,0")
			t.Setenv("TMUX_PANE", "%7")
			logged := captureLog(t)
			sess, err := NewLocal("local-pane", "/bin/sh", "", "local")
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			if marker, _ := envValue(sess.cmd.Env, "PANEMUX_SHIM_TMUX"); marker != "" {
				t.Fatalf("local pane inherited tmux opt-in: %q", marker)
			}
			if tc.failInstall && !strings.Contains(logged.String(), "pane environment customization unavailable") {
				t.Fatalf("failed installation was not reported: %q", logged.String())
			}
			if tc.enabled && !tc.failInstall {
				browser, _ := envValue(sess.cmd.Env, "BROWSER")
				tty := filepath.Join(t.TempDir(), "tty")
				run := exec.Command(browser, "https://example.com/auth") //nolint:gosec // G204: installed test shim
				run.Env = append(sess.cmd.Env, "PANEMUX_SHIM_TTY="+tty)
				if out, err := run.CombinedOutput(); err != nil || len(out) != 0 {
					t.Fatalf("local opener failed: %v: %s", err, out)
				}
				if got := readFileString(t, tty); got != "\x1b]7373;panemux-open;https://example.com/auth\a" {
					t.Fatalf("local notification = %q", got)
				}
			}
		})
	}
}

func TestNewLocalWithoutTheBrowserShim(t *testing.T) {
	testcap.RequirePTY(t)
	withBrowserShimEnabled(t, false)
	withShimCacheDir(t)

	sess, err := NewLocal("plain-pane", "/bin/sh", "", "plain")
	if err != nil {
		t.Fatalf("NewLocal: %v", err)
	}
	defer sess.Close()

	// The operator's own BROWSER (if any) must survive untouched; only the
	// shim must be absent.
	if browser, _ := envValue(sess.cmd.Env, "BROWSER"); strings.Contains(browser, "panemux-open") {
		t.Fatalf("BROWSER = %q, want no shim when it is disabled", browser)
	}
}

func TestNewLocalStartsEvenWhenTheShimCannotBeInstalled(t *testing.T) {
	testcap.RequirePTY(t)
	withBrowserShimEnabled(t, true)
	cachedir.SetFailingForTest(t, os.ErrPermission)

	sess, err := NewLocal("degraded-pane", "/bin/sh", "", "degraded")
	if err != nil {
		t.Fatalf("NewLocal: %v", err)
	}
	defer sess.Close()

	if sess.State() != StateConnected {
		t.Fatalf("state = %v, want the pane to start anyway", sess.State())
	}
	if browser, _ := envValue(sess.cmd.Env, "BROWSER"); strings.Contains(browser, "panemux-open") {
		t.Fatalf("BROWSER = %q, want no shim after a failed install", browser)
	}
}
func TestSSHShellCommandWithoutTheBrowserShim(t *testing.T) {
	withBrowserShimEnabled(t, false)

	tests := []struct {
		name string
		want string
		cfg  SSHConfig
	}{
		{
			name: "plain pane uses the SSH shell request",
			cfg:  SSHConfig{},
			want: "",
		},
		{
			name: "cwd only",
			cfg:  SSHConfig{Cwd: "/remote/home/demo"},
			want: "cd '/remote/home/demo' && exec $SHELL",
		},
		{
			name: "shell only",
			cfg:  SSHConfig{Shell: "/bin/zsh"},
			want: "exec '/bin/zsh'",
		},
		{
			name: "shell and cwd",
			cfg:  SSHConfig{Shell: "/bin/zsh", Cwd: "/remote/home/demo"},
			want: "cd '/remote/home/demo' && exec '/bin/zsh'",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := sshShellCommand("", tt.cfg)
			if err != nil {
				t.Fatalf("sshShellCommand: %v", err)
			}
			if got != tt.want {
				t.Fatalf("sshShellCommand = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSSHShellCommandWithTheBrowserShim(t *testing.T) {
	withBrowserShimEnabled(t, true)
	setup := urlopen.NewBrowserShim(true).SSHSetup()

	tests := []struct {
		name     string
		wantTail string
		cfg      SSHConfig
	}{
		{
			name:     "plain pane still starts a login shell",
			cfg:      SSHConfig{},
			wantTail: remoteLoginShellExec,
		},
		{
			name:     "cwd only keeps the existing exec form",
			cfg:      SSHConfig{Cwd: "/remote/home/demo"},
			wantTail: "cd '/remote/home/demo' && exec $SHELL",
		},
		{
			name:     "shell only keeps the existing exec form",
			cfg:      SSHConfig{Shell: "/bin/zsh"},
			wantTail: "exec '/bin/zsh'",
		},
		{
			name:     "shell and cwd keep the existing exec form",
			cfg:      SSHConfig{Shell: "/bin/zsh", Cwd: "/remote/home/demo"},
			wantTail: "cd '/remote/home/demo' && exec '/bin/zsh'",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := sshShellCommand("", tt.cfg)
			if err != nil {
				t.Fatalf("sshShellCommand: %v", err)
			}
			if want := shCommand(setup + tt.wantTail); got != want {
				t.Fatalf("sshShellCommand = %q, want %q", got, want)
			}
		})
	}
}

func TestSSHShellCommandRejectsInvalidPathsWithTheShimEnabled(t *testing.T) {
	withBrowserShimEnabled(t, true)

	for _, cfg := range []SSHConfig{
		{Cwd: "/remote/home/demo; rm -rf /"},
		{Shell: "/bin/zsh; id"},
		{Shell: "relative/shell"},
	} {
		if _, err := sshShellCommand("", cfg); err == nil {
			t.Fatalf("sshShellCommand(%+v) = nil, want a validation error", cfg)
		}
	}
}

// The whole remote command must be something a shell can parse, including
// the branch that starts a login shell.
func TestSSHShellCommandIsValidShellSyntax(t *testing.T) {
	withBrowserShimEnabled(t, true)

	for _, cfg := range []SSHConfig{
		{},
		{Cwd: "/remote/home/demo"},
		{Shell: "/bin/zsh", Cwd: "/remote/home/demo"},
	} {
		cmd, err := sshShellCommand("", cfg)
		if err != nil {
			t.Fatalf("sshShellCommand: %v", err)
		}
		check := exec.Command("sh", "-n", "-c", cmd) //nolint:gosec // G204: syntax-checking the generated command
		if out, err := check.CombinedOutput(); err != nil {
			t.Fatalf("generated command is not valid shell syntax: %v\n%s\n%s", err, cmd, out)
		}
	}
}
