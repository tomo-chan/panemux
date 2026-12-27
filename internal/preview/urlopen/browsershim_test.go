package urlopen

import (
	"reflect"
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
