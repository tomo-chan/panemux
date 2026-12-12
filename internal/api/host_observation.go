package api

import "panemux/internal/tasks"

// Task collections start in one order and may finish in another, and an SSH
// connection can be changed while one is in flight. The host observer (the
// Agent Board relay's bootstrap watcher) must see each host's newest result
// only, and nothing from a connection that has since been replaced, so every
// collection start takes a generation from a logical clock and a result older
// than the host's last accepted one is dropped.

// beginHostCollection orders full and live collection starts. A full
// collection uses one generation for all of its host results.
func (h *Handler) beginHostCollection() uint64 {
	h.hostGenerationsMu.Lock()
	defer h.hostGenerationsMu.Unlock()
	h.hostGeneration++
	return h.hostGeneration
}

// acceptHostResult reports whether result is the host's newest and still
// configured. Equal generations replace each other; only strictly older
// results are stale. A failed or pending result still advances the host's
// generation, so a late older result cannot follow it.
func (h *Handler) acceptHostResult(generation uint64, result tasks.HostResult) bool {
	h.cfgMu.RLock()
	defer h.cfgMu.RUnlock()
	if result.Name != "" {
		if _, ok := h.cfg.SSHConnections[result.Name]; !ok {
			return false
		}
	}
	h.hostGenerationsMu.Lock()
	defer h.hostGenerationsMu.Unlock()
	if h.hostGenerations == nil {
		h.hostGenerations = make(map[string]uint64)
	}
	if generation < h.hostGenerations[result.Name] {
		return false
	}
	h.hostGenerations[result.Name] = generation
	return true
}

// invalidateObservedConnections runs under cfgMu after a successful save. It
// leaves a newer generation behind so an in-flight result cannot repopulate
// an old target, and tells the observer the host is connecting again.
func (h *Handler) invalidateObservedConnections(names []string) {
	h.hostGenerationsMu.Lock()
	defer h.hostGenerationsMu.Unlock()
	if h.hostGenerations == nil {
		h.hostGenerations = make(map[string]uint64)
	}
	for _, name := range names {
		h.hostGeneration++
		h.hostGenerations[name] = h.hostGeneration
		if h.hostObserved != nil {
			h.hostObserved(tasks.HostResult{Name: name, Status: tasks.HostConnecting})
		}
	}
}
