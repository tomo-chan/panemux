// Package api provides HTTP REST API handlers for panemux.
package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"panemux/internal/config"
)

type activeWorkspaceRequest struct {
	ID string `json:"id"`
}

type workspaceRequest struct {
	Title string `json:"title"`
}

type workspaceTabPositionRequest struct {
	TabPosition string `json:"tab_position"`
}

type workspaceVerticalBarWidthRequest struct {
	VerticalBarWidth int `json:"vertical_bar_width"`
}

// GetLayout returns the current layout configuration.
func (h *Handler) GetLayout(w http.ResponseWriter, r *http.Request) {
	h.cfgMu.RLock()
	defer h.cfgMu.RUnlock()
	writeJSON(w, h.cfg.ActiveLayout())
}

// PutLayout updates the layout configuration and persists it.
func (h *Handler) PutLayout(w http.ResponseWriter, r *http.Request) {
	var layout config.LayoutNode
	if err := json.NewDecoder(r.Body).Decode(&layout); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	// Normalize before validating, saving and echoing, so a PUT stores and
	// returns exactly the shape a load would have produced. Without this the
	// echo is the raw request body — the one LayoutNode in an API response
	// that never passed through normalizeLayoutNode.
	//
	// Order matters, and it is finishLoad's: normalize, then expand.
	// ExpandLayoutPaths walks Children only, so expanding first would leave a
	// relocated root pane's `~/` cwd literal — it is still at the root when
	// expansion runs.
	layout = config.NormalizeLayout(layout)
	config.ExpandLayoutPaths(&layout)

	if err := config.ValidateLayout(layout); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]string{responseErrorKey: err.Error()})
		return
	}

	h.cfgMu.Lock()
	defer h.cfgMu.Unlock()
	snapshot := h.cfg.Snapshot()
	if !h.saveLayoutOrRollback(w, layout, snapshot) {
		return
	}

	writeJSON(w, layout)
}

// GetWorkspaces returns the configured workspaces and active workspace.
func (h *Handler) GetWorkspaces(w http.ResponseWriter, r *http.Request) {
	h.cfgMu.RLock()
	defer h.cfgMu.RUnlock()
	writeJSON(w, h.cfg.WorkspacesView())
}

// PutActiveWorkspace switches the active workspace.
func (h *Handler) PutActiveWorkspace(w http.ResponseWriter, r *http.Request) {
	var req activeWorkspaceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	h.cfgMu.Lock()
	defer h.cfgMu.Unlock()
	snapshot := h.cfg.Snapshot()
	if !h.cfg.SetActiveWorkspace(req.ID) {
		http.Error(w, "workspace not found", http.StatusNotFound)
		return
	}
	if !h.saveWorkspacesOrRollback(w, snapshot) {
		return
	}
	writeJSON(w, h.cfg.WorkspacesView())
}

// PutWorkspaceTabPosition updates workspace tab placement.
func (h *Handler) PutWorkspaceTabPosition(w http.ResponseWriter, r *http.Request) {
	var req workspaceTabPositionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	h.applyWorkspaceSettingUpdate(w, func() error { return h.cfg.SetWorkspaceTabPosition(req.TabPosition) })
}

// PutWorkspaceVerticalBarWidth updates the shared vertical workspace bar width.
func (h *Handler) PutWorkspaceVerticalBarWidth(w http.ResponseWriter, r *http.Request) {
	var req workspaceVerticalBarWidthRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	h.applyWorkspaceSettingUpdate(w, func() error { return h.cfg.SetWorkspaceVerticalBarWidth(req.VerticalBarWidth) })
}

// applyWorkspaceSettingUpdate takes the update as a func rather than as the
// error it returned, so the snapshot the rollback needs is taken before the
// setting is applied rather than after it.
func (h *Handler) applyWorkspaceSettingUpdate(w http.ResponseWriter, update func() error) {
	h.cfgMu.Lock()
	defer h.cfgMu.Unlock()
	snapshot := h.cfg.Snapshot()
	if err := update(); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]string{responseErrorKey: err.Error()})
		return
	}
	if !h.saveWorkspacesOrRollback(w, snapshot) {
		return
	}
	writeJSON(w, h.cfg.WorkspacesView())
}

// saveWorkspacesOrRollback persists a workspace change the caller has already
// applied in memory, and puts the config back when the write fails.
//
// The rollback is issue #204: Config.write() serializes the whole config, so a
// route cannot save before it mutates, and a route that answered 500 while
// leaving its mutation in place left the operator running a config they had
// been told was not saved — which the next successful write from any other
// route would then persist. It reports whether the caller may go on; a false
// result means the response has already been written.
func (h *Handler) saveWorkspacesOrRollback(w http.ResponseWriter, snapshot config.Snapshot) bool {
	if err := h.cfg.SaveWorkspaces(); err != nil {
		h.cfg.Restore(snapshot)
		http.Error(w, "failed to save workspaces", http.StatusInternalServerError)
		return false
	}
	return true
}

// saveLayoutOrRollback is saveWorkspacesOrRollback for the two routes that
// persist through SaveLayout, which reports its own failure differently to the
// dashboard and so cannot share the message.
func (h *Handler) saveLayoutOrRollback(w http.ResponseWriter, layout config.LayoutNode, snapshot config.Snapshot) bool {
	if err := h.cfg.SaveLayout(layout); err != nil {
		h.cfg.Restore(snapshot)
		http.Error(w, "failed to save layout", http.StatusInternalServerError)
		return false
	}
	return true
}

// PostWorkspace adds a new default local workspace and makes it active.
func (h *Handler) PostWorkspace(w http.ResponseWriter, r *http.Request) {
	h.cfgMu.Lock()
	defer h.cfgMu.Unlock()
	snapshot := h.cfg.Snapshot()
	workspace := h.cfg.AddDefaultWorkspace()
	var created []string
	for _, pane := range panesInLayout(workspace.Layout) {
		sess, err := h.createSession(pane, h.cfg.SSHConnections)
		if err != nil {
			h.rollbackNewWorkspace(snapshot, created)
			http.Error(w, fmt.Sprintf("failed to create session: %v", err), http.StatusInternalServerError)
			return
		}
		h.manager.Add(sess)
		created = append(created, sess.ID())
	}
	if err := h.cfg.SaveWorkspaces(); err != nil {
		h.rollbackNewWorkspace(snapshot, created)
		http.Error(w, "failed to save workspaces", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(h.cfg.WorkspacesView())
}

// rollbackNewWorkspace undoes a PostWorkspace that could not be completed.
//
// The sessions already created for the new workspace are closed and
// unregistered — with the workspace gone there is nothing left that lists
// them, so leaving them running would leak a PTY per attempt and keep their
// pane IDs taken against a retry — and the config goes back to the state it
// had before the workspace was added.
func (h *Handler) rollbackNewWorkspace(snapshot config.Snapshot, created []string) {
	for _, id := range created {
		_ = h.manager.Remove(id)
	}
	h.cfg.Restore(snapshot)
}

// DeleteWorkspace removes a workspace.
func (h *Handler) DeleteWorkspace(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	h.cfgMu.Lock()
	defer h.cfgMu.Unlock()
	view := h.cfg.WorkspacesView()
	if len(view.Items) <= 1 {
		http.Error(w, "cannot delete the last workspace", http.StatusConflict)
		return
	}
	snapshot := h.cfg.Snapshot()
	workspace, ok := h.cfg.RemoveWorkspace(id)
	if !ok {
		http.Error(w, "workspace not found", http.StatusNotFound)
		return
	}
	if !h.saveWorkspacesOrRollback(w, snapshot) {
		return
	}
	for _, pane := range panesInLayout(workspace.Layout) {
		_ = h.manager.Remove(pane.ID)
		h.clearPreferredCWDs(pane.ID)
		h.clearGitInfoCache(pane.ID)
	}
	writeJSON(w, h.cfg.WorkspacesView())
}

// PutWorkspace updates workspace metadata.
func (h *Handler) PutWorkspace(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req workspaceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]string{responseErrorKey: "workspace title must not be empty"})
		return
	}
	h.cfgMu.Lock()
	defer h.cfgMu.Unlock()
	snapshot := h.cfg.Snapshot()
	if !h.cfg.RenameWorkspace(id, title) {
		http.Error(w, "workspace not found", http.StatusNotFound)
		return
	}
	if !h.saveWorkspacesOrRollback(w, snapshot) {
		return
	}
	writeJSON(w, h.cfg.WorkspacesView())
}

// PutWorkspaceLayout updates a specific workspace layout.
func (h *Handler) PutWorkspaceLayout(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var layout config.LayoutNode
	if err := json.NewDecoder(r.Body).Decode(&layout); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	// Normalize before validating, saving and echoing, so a PUT stores and
	// returns exactly the shape a load would have produced. Without this the
	// echo is the raw request body — the one LayoutNode in an API response
	// that never passed through normalizeLayoutNode.
	//
	// Order matters, and it is finishLoad's: normalize, then expand.
	// ExpandLayoutPaths walks Children only, so expanding first would leave a
	// relocated root pane's `~/` cwd literal — it is still at the root when
	// expansion runs.
	layout = config.NormalizeLayout(layout)
	config.ExpandLayoutPaths(&layout)

	if err := config.ValidateLayout(layout); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]string{responseErrorKey: err.Error()})
		return
	}

	h.cfgMu.Lock()
	defer h.cfgMu.Unlock()
	snapshot := h.cfg.Snapshot()
	if !h.cfg.UpdateWorkspaceLayout(id, layout) {
		http.Error(w, "workspace not found", http.StatusNotFound)
		return
	}
	if !h.saveWorkspacesOrRollback(w, snapshot) {
		return
	}
	writeJSON(w, layout)
}

func panesInLayout(layout config.LayoutNode) []*config.PaneConfig {
	var panes []*config.PaneConfig
	var walk func([]config.LayoutChild)
	walk = func(children []config.LayoutChild) {
		for i := range children {
			if children[i].Pane != nil {
				panes = append(panes, children[i].Pane)
			}
			walk(children[i].Children)
		}
	}
	walk(layout.Children)
	return panes
}
