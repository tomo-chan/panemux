package session

import "testing"

type testEnvironmentCustomizer struct { //nolint:govet // fieldalignment: test-only fields are grouped by use
	local []string
	tmux  TmuxEnvironment
	ssh   string
	err   error
}

func (c testEnvironmentCustomizer) LocalEnvironment() ([]string, error) { return c.local, c.err }
func (c testEnvironmentCustomizer) SSHSetup() string                    { return c.ssh }
func (c testEnvironmentCustomizer) TmuxEnvironment() TmuxEnvironment    { return c.tmux }

func TestEnvironmentCustomizerReplacesTheProcessWideHook(t *testing.T) {
	customizer := &testEnvironmentCustomizer{local: []string{"PANEMUX_TEST=1"}}
	SetEnvironmentCustomizer(customizer)
	t.Cleanup(func() { SetEnvironmentCustomizer(nil) })

	if got := currentEnvironmentCustomizer(); got != customizer {
		t.Fatalf("currentEnvironmentCustomizer = %#v, want the configured customizer", got)
	}
}
