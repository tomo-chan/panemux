package session

import (
	"sync"

	"panemux/internal/ports"
)

var activeWorkdirResolverState struct {
	resolver ports.ActiveWorkdirResolver
	sync.RWMutex
}

// SetActiveWorkdirResolver installs the agent-observation implementation used
// by sessions created in this process. Composition owns the implementation;
// nil makes active-workdir lookup report no agent activity.
func SetActiveWorkdirResolver(resolver ports.ActiveWorkdirResolver) {
	activeWorkdirResolverState.Lock()
	defer activeWorkdirResolverState.Unlock()
	activeWorkdirResolverState.resolver = resolver
}

func currentActiveWorkdirResolver() ports.ActiveWorkdirResolver {
	activeWorkdirResolverState.RLock()
	defer activeWorkdirResolverState.RUnlock()
	return activeWorkdirResolverState.resolver
}

func resolveObservedActiveWorkdirs(observation ports.ActiveWorkdirObservation) ([]string, error) {
	resolver := currentActiveWorkdirResolver()
	if resolver == nil {
		return nil, nil
	}
	return resolver.ResolveActiveWorkdirs(observation)
}
