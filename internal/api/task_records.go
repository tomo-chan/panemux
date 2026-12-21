package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"panemux/internal/adapters/store"
	"panemux/internal/agent"
	"panemux/internal/ports"
	"panemux/internal/tasks"
)

// newTaskRecordStore composes the record store with the registry's record
// policy. The store owns the file format; this is the entry-side composition
// that decides which registered agents collect tasks.
func newTaskRecordStore(path string) ports.TaskRecordStore {
	return store.NewRecordStore(path, func(agentName string) store.AgentRecordStatus {
		definition, registered := agent.Lookup(agent.ID(agentName))
		return store.AgentRecordStatus{
			Registered:    registered,
			CollectsTasks: registered && definition.Has(agent.Collect),
		}
	})
}

// taskRecordBodyLimit bounds a PUT /api/tasks/records body. The largest valid
// record — twenty labels of 32 characters — is well under 4 KiB.
const taskRecordBodyLimit = 64 << 10

// taskRecordPayload is the body of PUT /api/tasks/records and its response.
// Both fields are always present in the response, so the dashboard can apply
// it to the task as it is.
type taskRecordPayload struct {
	Host      string   `json:"host"`
	Agent     string   `json:"agent"`
	SessionID string   `json:"session_id"`
	Labels    []string `json:"labels"`
	Done      bool     `json:"done"`
}

// PutTaskRecord replaces what a person recorded about one task: whether it is
// done, and its labels (issue #256). The task is named by host, agent and
// session ID; a task without a session ID cannot carry a record.
func (h *Handler) PutTaskRecord(w http.ResponseWriter, r *http.Request) {
	if refuseCrossSite(w, r) {
		return
	}
	var req taskRecordPayload
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, taskRecordBodyLimit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	// Clearing a record is allowed for any host, so the records of a host
	// removed from ssh_connections can still be removed; only adding one
	// needs the host to be configured.
	clearing := !req.Done && len(req.Labels) == 0
	if req.Host != "" && !clearing {
		if _, ok := h.sshConnections()[req.Host]; !ok {
			http.Error(w, tasks.ErrUnknownHost.Error(), http.StatusNotFound)
			return
		}
	}

	saved, err := h.taskRecords.Put(ports.TaskRecord{
		Host: req.Host, Agent: req.Agent, SessionID: req.SessionID, Done: req.Done, Labels: req.Labels,
	})
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, ports.ErrInvalidTaskRecord) {
			status = http.StatusBadRequest
		}
		http.Error(w, err.Error(), status)
		return
	}
	labels := saved.Labels
	if labels == nil {
		labels = []string{}
	}
	writeJSON(w, taskRecordPayload{
		Host: saved.Host, Agent: saved.Agent, SessionID: saved.SessionID, Done: saved.Done, Labels: labels,
	})
}

// applyTaskRecords sets each task's record on its response entry. Only a task
// with a session ID can have one. A record whose task is not listed is left
// in the store: the session may be listed again.
func applyTaskRecords(list []taskResponse, records map[ports.TaskRecordKey]ports.TaskRecord) {
	for i := range list {
		task := &list[i]
		if task.SessionID == "" {
			continue
		}
		rec, ok := records[ports.TaskRecordKey{Host: task.Host, Agent: task.Agent, SessionID: task.SessionID}]
		if !ok {
			continue
		}
		task.Done = rec.Done
		task.Labels = rec.Labels
	}
}

// knownTaskLabels is every label in records, once each, in case-insensitive
// alphabetical order. Labels that differ only in case are different labels;
// between those the byte order decides, so the order does not depend on the
// map's.
func knownTaskLabels(records map[ports.TaskRecordKey]ports.TaskRecord) []string {
	seen := make(map[string]bool)
	var labels []string
	for _, rec := range records {
		for _, label := range rec.Labels {
			if !seen[label] {
				seen[label] = true
				labels = append(labels, label)
			}
		}
	}
	slices.SortFunc(labels, func(a, b string) int {
		if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	return labels
}
