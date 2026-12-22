// Package api provides HTTP REST API handlers for panemux.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"

	"panemux/internal/config"
)

// GetSessions lists all active sessions.
func (h *Handler) GetSessions(w http.ResponseWriter, r *http.Request) {
	sessions := h.manager.List()
	selected := make(map[string]bool)
	for _, id := range r.URL.Query()["git_info"] {
		selected[id] = true
	}
	list := make([]sessionInfo, 0, len(sessions))
	for _, s := range sessions {
		if h.boardAttaches.isAttach(s.ID()) {
			continue // the board's attach is not a pane
		}
		info := sessionInfo{
			ID:    s.ID(),
			Type:  string(s.Type()),
			Title: s.Title(),
			State: string(s.State()),
		}
		if selected[s.ID()] {
			git, ok := h.gitInfoCache.ReadOrRefresh(s.ID(),
				func(ctx context.Context, _ gitInfoResponse, _ bool) (gitInfoResponse, bool) {
					return h.computeGitInfo(ctx, s)
				})
			if ok {
				info.GitInfo = &git
			}
		}
		list = append(list, info)
	}
	writeJSON(w, list)
}

// PostSession creates a new session dynamically.
func (h *Handler) PostSession(w http.ResponseWriter, r *http.Request) {
	var pane config.PaneConfig
	if err := json.NewDecoder(r.Body).Decode(&pane); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	config.ExpandPanePaths(&pane)

	if err := config.ValidatePane(&pane); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]string{responseErrorKey: err.Error()})
		return
	}

	if _, exists := h.manager.Get(pane.ID); exists {
		http.Error(w, "session already exists", http.StatusConflict)
		return
	}

	sess, err := h.createSession(&pane, h.sshConnections())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	h.manager.Add(sess)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(sessionInfo{
		ID:    sess.ID(),
		Type:  string(sess.Type()),
		Title: sess.Title(),
		State: string(sess.State()),
	})
}

// DeleteSession terminates a session by ID and removes it from the layout.
func (h *Handler) DeleteSession(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, ok := h.manager.Get(id); !ok {
		http.Error(w, fmt.Sprintf("session %s not found", id), http.StatusNotFound)
		return
	}

	// The layout change is persisted before the session is touched, which is
	// the order DeleteWorkspace already used and the one issue #204 settled on
	// for both. Closing the session first meant a failed write answered 500
	// for a pane whose PTY was already gone: nothing the operator could retry.
	h.cfgMu.Lock()
	snapshot := h.cfg.Snapshot()
	h.cfg.RemovePaneFromLayout(id)
	saved := h.saveLayoutOrRollback(w, h.cfg.Layout, snapshot)
	h.cfgMu.Unlock()
	if !saved {
		return
	}

	_ = h.manager.Remove(id)
	h.clearPreferredCWDs(id)
	h.clearGitInfoCache(id)
	h.closeSessionForwards(id)
	w.WriteHeader(http.StatusNoContent)
}

// RestartSession recreates a session from its original config.
func (h *Handler) RestartSession(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	// Creating the replacement session happens outside the manager's lock (it
	// can block on a real SSH dial), so two concurrent restarts for the same
	// pane would otherwise each build their own session independently; the
	// one that finishes last would win the manager swap while the other's
	// session is silently discarded unused. Serialize per-id instead of
	// letting that race play out.
	if !h.beginRestart(id) {
		http.Error(w, "a restart is already in progress for this session", http.StatusConflict)
		return
	}
	defer h.endRestart(id)

	// The pane config is read under cfgMu and used after it is released:
	// nothing changes a stored PaneConfig in place (see config.Snapshot).
	var found *config.PaneConfig
	h.cfgMu.RLock()
	for _, p := range h.cfg.AllPanes() {
		if p.ID == id {
			found = p
			break
		}
	}
	h.cfgMu.RUnlock()
	if found == nil {
		http.Error(w, "session config not found", http.StatusNotFound)
		return
	}

	// Create the replacement session before touching the manager. If this fails
	// (e.g. a transient SSH dial error), the existing session for id stays
	// registered instead of being orphaned, so /ws and /git-info keep working
	// against it and the frontend's disconnected-status recovery path can retry.
	sess, err := h.createSession(found, h.sshConnections())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	h.manager.Remove(id) //nolint:errcheck // ok if already gone
	h.clearPreferredCWDs(id)
	h.clearGitInfoCache(id)
	h.closeSessionForwards(id)
	h.manager.Add(sess)
	w.WriteHeader(http.StatusOK)
}

// GetDisplay returns the display configuration.
func (h *Handler) GetDisplay(w http.ResponseWriter, r *http.Request) {
	display := h.cfg.Display
	display.TaskDashboardShortcut = display.TaskDashboardShortcutKey()
	writeJSON(w, display)
}

type sessionInfo struct {
	GitInfo *gitInfoResponse `json:"git_info,omitempty"`
	ID      string           `json:"id"`
	Type    string           `json:"type"`
	Title   string           `json:"title"`
	State   string           `json:"state"`
}

// beginRestart claims the per-id restart guard, returning false if a restart
// for id is already in progress.
func (h *Handler) beginRestart(id string) bool {
	h.restartMu.Lock()
	defer h.restartMu.Unlock()

	if _, ok := h.restartInFlight[id]; ok {
		return false
	}
	h.restartInFlight[id] = struct{}{}
	return true
}

// endRestart releases the per-id restart guard claimed by beginRestart.
func (h *Handler) endRestart(id string) {
	h.restartMu.Lock()
	defer h.restartMu.Unlock()

	delete(h.restartInFlight, id)
}
