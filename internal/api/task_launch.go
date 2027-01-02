package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"panemux/internal/app"
	"panemux/internal/ports"
)

// taskLaunchBodyLimit bounds a POST /api/tasks body. A prompt is at most
// 32 KiB, and JSON may escape each byte into six.
const taskLaunchBodyLimit = 256 << 10

// taskLaunchRequest is the body of POST /api/tasks.
type taskLaunchRequest struct {
	Host   string   `json:"host"`
	Agent  string   `json:"agent"`
	CWD    string   `json:"cwd"`
	Prompt string   `json:"prompt"`
	Labels []string `json:"labels"`
}

// taskLaunched is the API wire shape of a started or resumed task. The
// application value calls its first field task_id; this endpoint's established
// contract calls it id.
type taskLaunched struct {
	TaskID      string `json:"id,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	TmuxSession string `json:"tmux_session"`
}

func launchedResponse(launched app.Launched) taskLaunched {
	return taskLaunched{TaskID: launched.TaskID, SessionID: launched.SessionID, TmuxSession: launched.TmuxSession}
}

// taskLaunchResponse is a started task. Labels are the labels recorded for
// it; RecordsError is why they could not be, in which case the task was
// still started. PendingLabels are the labels of a task whose agent picks
// its session ID itself (Codex or Devin CLI), held until a collection finds
// its session (app.PendingLabels).
type taskLaunchResponse struct {
	taskLaunched
	RecordsError  string   `json:"records_error,omitempty"`
	Labels        []string `json:"labels,omitempty"`
	PendingLabels []string `json:"pending_labels,omitempty"`
}

// taskResumeRequest is the body of POST /api/tasks/resume. An empty agent uses
// the composed application default.
type taskResumeRequest struct {
	Host      string `json:"host"`
	Agent     string `json:"agent"`
	SessionID string `json:"session_id"`
}

// PostTask starts a new task of an agent that declares launch on a host, in
// a detached tmux session of its own, and records the labels it was given
// (issues #257 and #264): at once when the launch named the session ID,
// otherwise once a collection finds the session. No pane is created: the
// dashboard attaches one when the task is opened.
func (h *Handler) PostTask(w http.ResponseWriter, r *http.Request) {
	if refuseCrossSite(w, r) {
		return
	}
	var req taskLaunchRequest
	if !decodeStrict(w, r, taskLaunchBodyLimit, &req) {
		return
	}
	if !h.tasks.CanLaunch(req.Agent) {
		http.Error(w, "agent must be one of: "+strings.Join(h.tasks.LaunchAgents(), ", "), http.StatusBadRequest)
		return
	}
	// Labels are checked before anything starts, so a label that would be
	// refused cannot leave a running task without the labels it was meant
	// to have.
	labels, err := ports.NormalizeTaskLabels(req.Labels)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	launched, err := h.tasks.Launch(r.Context(), app.LaunchRequest{
		Host: req.Host, Agent: req.Agent, CWD: req.CWD, Prompt: req.Prompt,
	})
	if err != nil {
		h.writeTaskLaunchError(w, err, ports.DiagnosticActionLaunch)
		return
	}
	resp := taskLaunchResponse{taskLaunched: launchedResponse(launched)}
	switch {
	case len(labels) == 0:
	case launched.SessionID == "":
		h.pendingTaskLabels.Add(req.Host, req.Agent, launched.TmuxSession, labels)
		resp.PendingLabels = labels
	default:
		saved, err := h.taskRecords.Put(ports.TaskRecord{
			Host: req.Host, Agent: req.Agent, SessionID: launched.SessionID, Labels: labels,
		})
		if err != nil {
			resp.RecordsError = err.Error()
		} else {
			resp.Labels = saved.Labels
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(resp)
}

// PostTaskResume reopens a stopped task of an agent that declares resume
// (`claude --resume`, `codex resume`, `devin --resume`) in a new detached
// tmux session. The task keeps its session ID, so its record — done and
// labels — carries over unchanged.
func (h *Handler) PostTaskResume(w http.ResponseWriter, r *http.Request) {
	if refuseCrossSite(w, r) {
		return
	}
	var req taskResumeRequest
	if !decodeStrict(w, r, taskRecordBodyLimit, &req) {
		return
	}
	launched, err := h.tasks.Resume(r.Context(), req.Host, req.Agent, req.SessionID)
	if err != nil {
		h.writeTaskLaunchError(w, err, ports.DiagnosticActionResume)
		return
	}
	writeJSON(w, launchedResponse(launched))
}

// decodeStrict decodes a JSON body, refusing unknown fields, and answers 400
// itself when it cannot.
func decodeStrict(w http.ResponseWriter, r *http.Request, limit int64, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return false
	}
	return true
}

// writeTaskLaunchError maps a launch or resume failure to its status: the
// request was wrong (400), named no configured host (404), the host or the
// task's state refused it (409), or the host could not be reached (502).
func (h *Handler) writeTaskLaunchError(
	w http.ResponseWriter, err error, action ports.DiagnosticTaskAction,
) {
	var refused *app.LaunchError
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, app.ErrInvalidLaunch):
		status = http.StatusBadRequest
	case errors.Is(err, app.ErrUnknownHost):
		status = http.StatusNotFound
	case errors.Is(err, app.ErrNoStoppedTask), errors.As(err, &refused):
		status = http.StatusConflict
	}
	if status == http.StatusConflict && stateCheckConflict(err) {
		h.diagnostics.RecordTaskConflict(action, missingCLIRefusal(err))
	}
	http.Error(w, err.Error(), status)
}

// stateCheckConflict reports the 409s produced before launch execution: the
// task-state and host-prerequisite checks. Errors once execution setup has
// begun (writing the prompt, starting tmux, or handing over to the shell) are
// failures, not conflicts.
func stateCheckConflict(err error) bool {
	if errors.Is(err, app.ErrNoStoppedTask) {
		return true
	}
	var refused *app.LaunchError
	if !errors.As(err, &refused) {
		return false
	}
	switch refused.Code {
	case app.RefusedTmuxExists, app.RefusedNoTmux, app.RefusedNoCWD:
		return true
	}
	return missingCLIRefusal(err)
}

// missingCLIRefusal reports the cached-probe refusal whose code is no-<agent>.
// The launch script's own no-tmux/no-cwd codes are host state, not a missing CLI.
func missingCLIRefusal(err error) bool {
	var refused *app.LaunchError
	if !errors.As(err, &refused) {
		return false
	}
	return strings.HasPrefix(refused.Code, "no-") &&
		refused.Code != app.RefusedNoTmux && refused.Code != app.RefusedNoCWD
}
