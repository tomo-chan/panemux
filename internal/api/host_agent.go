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
	"panemux/internal/hosttools"
	"panemux/internal/relay"
)

func (h *Handler) dialHostAgent(ctx context.Context, target host.Host, path string) (net.Conn, error) {
	conn, err := h.execution.Connect(ctx, string(target))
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

// WriteRelayMessage delivers one relay write to a host's agent, admitted
// under the agent tool's lifecycle like observation calls. It is exported
// for the entry point's relay composition.
func (h *Handler) WriteRelayMessage(ctx context.Context, name host.Host, write relay.Write) error {
	release, err := h.hostTools.BeginCall(hosttools.AgentTool, name)
	if err != nil {
		return fmt.Errorf("admit host agent call: %w", err)
	}
	defer release()
	if err := h.hostAgent.WriteMessage(ctx, name, write); err != nil {
		return fmt.Errorf("write host agent relay message: %w", err)
	}
	return nil
}

// RelayStream connects one host's relay stream under the agent tool call
// lifecycle. The lease intentionally covers the whole stream and is enrolled
// as interruptible: cancellation never acks a row, while ending the lease is
// what lets an agent lifecycle drain finish.
func (h *Handler) RelayStream(
	ctx context.Context, name host.Host, team string, handler hostagent.RelayRowHandler,
) error {
	streamCtx, cancelStream := context.WithCancel(ctx)
	release, err := h.hostTools.BeginInterruptibleCall(hosttools.AgentTool, name, cancelStream)
	if err != nil {
		cancelStream()
		return fmt.Errorf("admit host agent call: %w", err)
	}
	defer release()
	defer cancelStream()
	if err := h.hostAgent.Relay(streamCtx, name, team, handler); err != nil {
		return fmt.Errorf("host agent relay stream: %w", err)
	}
	//coverage:exempt relay streams have no successful termination path; receiveRelayRows only returns errors
	return nil
}

// RelayRoster reads one host's agmsg roster through its agent, admitted under
// the same lifecycle as the other agent operations.
func (h *Handler) RelayRoster(ctx context.Context, name host.Host, team string) ([]string, error) {
	release, err := h.hostTools.BeginCall(hosttools.AgentTool, name)
	if err != nil {
		return nil, fmt.Errorf("admit host agent call: %w", err)
	}
	defer release()
	members, err := h.hostAgent.Roster(ctx, name, team)
	if err != nil {
		return nil, fmt.Errorf("read host agent relay roster: %w", err)
	}
	return members, nil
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
