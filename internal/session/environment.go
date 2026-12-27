package session

import (
	"sync"

	"panemux/internal/ports"
)

// EnvironmentCustomizer is the session-local name of the neutral pane
// environment port. Implementations live outside this package; composition
// installs them here.
type EnvironmentCustomizer = ports.PaneEnvironment

// TmuxEnvironment is the session-local name of the neutral remote tmux
// environment description.
type TmuxEnvironment = ports.TmuxEnvironment

func tmuxEnvironmentActive(e ports.TmuxEnvironment) bool {
	return e.Install != "" && e.Executable != "" && len(e.Variables) != 0 && e.ShellSetup != ""
}

var environmentCustomizerState struct {
	customizer ports.PaneEnvironment
	sync.RWMutex
}

// SetEnvironmentCustomizer configures the process-wide environment behavior
// used by sessions created afterwards. Composition (cmd/panemux) installs the
// implementation; nil leaves terminal startup uncustomized.
func SetEnvironmentCustomizer(customizer ports.PaneEnvironment) {
	environmentCustomizerState.Lock()
	defer environmentCustomizerState.Unlock()
	environmentCustomizerState.customizer = customizer
}

func currentEnvironmentCustomizer() ports.PaneEnvironment {
	environmentCustomizerState.RLock()
	defer environmentCustomizerState.RUnlock()
	return environmentCustomizerState.customizer
}

// CurrentEnvironmentCustomizer returns the implementation composition most
// recently installed. It is read-only exposure of process-wide wiring, used
// by composition tests.
func CurrentEnvironmentCustomizer() ports.PaneEnvironment {
	return currentEnvironmentCustomizer()
}
