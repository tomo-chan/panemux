package api

import (
	"errors"
	"net/http"

	"panemux/internal/tasks"
)

// taskInputGivenRequest is the body of POST /api/tasks/input-given.
type taskInputGivenRequest struct {
	Host          *string `json:"host,omitempty"`
	WaitSignature string  `json:"wait_signature"`
}

// PostTaskInputGiven marks a codex approval request answered ("Input
// given", issue #384), naming it by the wait signature GET /api/tasks gave.
// The task is shown busy again from the next collection; it answers 204.
// Cross-site requests are refused by the /api middleware.
func (h *Handler) PostTaskInputGiven(w http.ResponseWriter, r *http.Request) {
	var req taskInputGivenRequest
	if !decodeStrict(w, r, taskRecordBodyLimit, &req) {
		return
	}
	var hosts []string
	if req.Host != nil {
		if *req.Host != "" {
			if _, known := h.sshConnections()[*req.Host]; !known {
				http.Error(w, "unknown host", http.StatusNotFound)
				return
			}
		}
		hosts = append(hosts, *req.Host)
	}
	if err := h.tasks.DismissWait(req.WaitSignature, hosts...); errors.Is(err, tasks.ErrInvalidWait) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
