package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"panemux/internal/app"
	"panemux/internal/host"
	"panemux/internal/hostagent"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
)

func (h *Handler) dialHostAgent(ctx context.Context, target host.Host, path, endpoint string) (net.Conn, error) {
	var conn hostexec.Conn
	var err error
	if endpoint == "" {
		conn, err = h.execution.Connect(ctx, string(target))
	} else {
		conn, err = h.execution.ConnectEndpoint(ctx, string(target), endpoint)
	}
	if err != nil {
		return nil, fmt.Errorf("host agent connection: %w", err)
	}
	dialer, ok := conn.(interface {
		DialUnix(context.Context, string) (net.Conn, error)
	})
	if !ok {
		return nil, errors.New("SSH streamlocal unavailable")
	}
	stream, err := dialer.DialUnix(ctx, path)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			h.execution.Forget(string(target))
		}
		return nil, fmt.Errorf("open host agent channel: %w", err)
	}
	return stream, nil
}

// ObserveHostAgent observes one host through its host agent. It is exported
// for the entry point's composition of the task application observer.
func (h *Handler) ObserveHostAgent(
	ctx context.Context, name string, full bool,
) (app.HostResult, []app.Task, error) {
	return h.observeHostAgent(ctx, name, full) //nolint:wrapcheck // transparent composition seam
}

func (h *Handler) observeHostAgent(
	ctx context.Context, name string, full bool,
) (app.HostResult, []app.Task, error) {
	release, err := h.hostTools.BeginCall(hosttools.AgentTool, host.Host(name))
	if err != nil {
		return app.HostResult{}, nil, fmt.Errorf("admit host agent call: %w", err)
	}
	defer release()
	result, list, err := h.hostAgent.Observe(ctx, name, full)
	if err != nil {
		return app.HostResult{}, nil, fmt.Errorf("observe host agent: %w", err)
	}
	return result, list, nil
}

// WriteHostAgent sends one acknowledged Agent Board write through one host's
// resident agent. It is exported for the entry point's board composition and
// uses the same tool admission lane as observation so updates cannot replace
// the agent mid-write.
func (h *Handler) WriteHostAgent(ctx context.Context, name, endpoint string, write hostagent.WriteRequest) error {
	release, err := h.hostTools.BeginCall(hosttools.AgentTool, host.Host(name))
	if err != nil {
		return fmt.Errorf("admit host agent call: %w", err)
	}
	defer release()
	if err := h.hostAgent.Write(ctx, name, endpoint, write); err != nil {
		return fmt.Errorf("write host agent: %w", err)
	}
	return nil
}

func (h *Handler) GetHostAgent(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	state, err := h.hostTools.Check(ctx, hosttools.AgentTool, host.Host(r.URL.Query().Get("host")))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeJSON(w, state)
}

const (
	agentUpdateAction  = "update"
	agentInstallAction = "install"
	agentEnableAction  = "enable"
	agentStopAction    = "stop"
	agentRemoveAction  = "remove"
)

func (h *Handler) PostHostAgent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Host   string `json:"host"`
		Action string `json:"action"`
	}
	if !decodeStrict(w, r, taskRecordBodyLimit, &req) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	target := host.Host(req.Host)
	var err error
	var state hosttools.State
	switch req.Action {
	case agentEnableAction:
		state, err = h.hostTools.EnableAgent(ctx, target)
	case agentInstallAction, agentUpdateAction:
		state, err = h.hostTools.Install(ctx, hosttools.AgentTool, target)
	case agentStopAction:
		err = h.hostTools.StopAgent(ctx, target)
	case agentRemoveAction:
		err = h.hostTools.RemoveAgent(ctx, target)
	default:
		http.Error(w, "invalid agent action", http.StatusUnprocessableEntity)
		return
	}
	if errors.Is(err, hosttools.ErrUnknownHost) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if req.Action == agentStopAction || req.Action == agentRemoveAction {
		state, err = h.hostTools.Check(ctx, hosttools.AgentTool, target)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, state)
}
