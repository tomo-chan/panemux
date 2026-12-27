package urlopen

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"panemux/internal/ports"
)

func TestBrowserShimDisabledKeepsOnlyTheLocalOptInClearance(t *testing.T) {
	shim := NewBrowserShim(false)
	env, err := shim.LocalEnvironment()
	if err != nil {
		t.Fatalf("LocalEnvironment: %v", err)
	}
	if len(env) != 1 || env[0] != "PANEMUX_SHIM_TMUX=" {
		t.Fatalf("LocalEnvironment = %#v, want only the cleared tmux marker", env)
	}
	if got := shim.SSHSetup(); got != "" {
		t.Fatalf("SSHSetup = %q, want none", got)
	}
	if got := shim.TmuxEnvironment(); !reflect.DeepEqual(got, ports.TmuxEnvironment{}) {
		t.Fatalf("TmuxEnvironment = %#v, want none", got)
	}
}

func TestBrowserShimEnabledInstallsTheLocalEnvironment(t *testing.T) {
	cacheDir := withShimCacheDir(t)
	t.Setenv("PATH", "/usr/bin:/bin")

	env, err := NewBrowserShim(true).LocalEnvironment()
	if err != nil {
		t.Fatalf("LocalEnvironment: %v", err)
	}
	if len(env) == 0 || env[0] != "PANEMUX_SHIM_TMUX=" {
		t.Fatalf("LocalEnvironment first entry = %#v, want the cleared tmux marker", env)
	}

	shimDir := filepath.Join(cacheDir, "panemux", "bin")
	if got, ok := envValue(env, "BROWSER"); !ok || got != filepath.Join(shimDir, browserShimPrimaryName) {
		t.Fatalf("BROWSER = %q, %v; want %q", got, ok, filepath.Join(shimDir, browserShimPrimaryName))
	}
	if got, ok := envValue(env, "PATH"); !ok || !strings.HasPrefix(got, shimDir+string(filepath.ListSeparator)) {
		t.Fatalf("PATH = %q, %v; want the shim directory first", got, ok)
	}
	if got, ok := envValue(env, "PANEMUX_SHIM_FALLBACK_PATH"); !ok || got != "/usr/bin:/bin" {
		t.Fatalf("PANEMUX_SHIM_FALLBACK_PATH = %q, %v", got, ok)
	}
}

func TestBrowserShimEnabledProvidesTheRemoteEnvironment(t *testing.T) {
	shim := NewBrowserShim(true)

	setup := shim.SSHSetup()
	for _, fragment := range []string{"PANEMUX_SHIM_DIR=", "BROWSER=", "PANEMUX_SHIM_FALLBACK_PATH="} {
		if !strings.Contains(setup, fragment) {
			t.Fatalf("SSHSetup = %q, want fragment %q", setup, fragment)
		}
	}

	env := shim.TmuxEnvironment()
	if env.Install == "" || env.Executable != `"$PANEMUX_SHIM_DIR/panemux-open"` || env.ShellSetup == "" {
		t.Fatalf("TmuxEnvironment = %#v, want install, executable and shell setup", env)
	}
	wantVariables := []string{`"BROWSER=$PANEMUX_SHIM_DIR/panemux-open"`, `PANEMUX_SHIM_TMUX=1`}
	if !reflect.DeepEqual(env.Variables, wantVariables) {
		t.Fatalf("TmuxEnvironment variables = %#v, want %#v", env.Variables, wantVariables)
	}
}
