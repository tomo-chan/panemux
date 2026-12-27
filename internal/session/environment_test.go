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

func TestTmuxEnvironmentActiveRequiresEveryFragment(t *testing.T) {
	full := TmuxEnvironment{
		Install:    "install",
		Executable: "executable",
		ShellSetup: "shell setup",
		Variables:  []string{"VARIABLE=1"},
	}
	if !tmuxEnvironmentActive(full) {
		t.Fatal("a complete tmux environment must be active")
	}

	for name, mutate := range map[string]func(*TmuxEnvironment){
		"missing install":    func(e *TmuxEnvironment) { e.Install = "" },
		"missing executable": func(e *TmuxEnvironment) { e.Executable = "" },
		"missing shell":      func(e *TmuxEnvironment) { e.ShellSetup = "" },
		"missing variables":  func(e *TmuxEnvironment) { e.Variables = nil },
	} {
		t.Run(name, func(t *testing.T) {
			partial := full
			mutate(&partial)
			if tmuxEnvironmentActive(partial) {
				t.Fatalf("partial tmux environment %#v must not be active", partial)
			}
		})
	}
}
