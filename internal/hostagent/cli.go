package hostagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/app"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
	"panemux/internal/relay"
	"panemux/internal/session"

	"panemux/internal/agmsg"
)

const versionCommand = "version"
const startCommand = "start"
const stopCommand = "stop"
const serveCommand = "__serve"

var startAgent = Start
var stopAgent = Stop

// RunCommand executes the agent CLI and returns its process exit status.
func RunCommand(version string) int {
	if err := runCommand(version); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitCode(err)
	}
	return 0
}

// serveLaunchLink connects the observation service and launch use case in
// the agent's composition. The agent only serves observations, but keeping
// the same composition shape avoids a partial service.
type serveLaunchLink struct{ service *app.Service }

func (l *serveLaunchLink) FindResumeTarget(
	ctx context.Context, host, agent, sessionID, tmuxSession string,
) (ports.ResumeTarget, bool, error) {
	target, found, err := l.service.FindResumeTarget(ctx, host, agent, sessionID, tmuxSession)
	return target, found, err //nolint:wrapcheck // transparent composition link
}

func (l *serveLaunchLink) InvalidateObservation(host string) {
	l.service.InvalidateObservation(host)
}

func (l *serveLaunchLink) ResetProbe(host string) {
	l.service.ResetProbe(host)
}

func exitCode(err error) int {
	if errors.Is(err, ErrAlreadyRunning) {
		return AlreadyRunningExitCode
	}
	return 1
}

// newObservationService composes the application service whose local
// observation the agent serves. The launch use case is part of the service's
// composition but is not routed through the agent protocol.
func newObservationService() (*app.Service, error) {
	execution := hostexec.New(hostexec.Options{})
	observer := hostlink.New(hostlink.Options{
		Registrations: agent.Registrations(),
		Execution:     execution,
	})
	link := &serveLaunchLink{}
	launcher, err := app.NewTaskLauncher(app.TaskLauncherOptions{
		Registrations: agent.DriverRegistrations(),
		// The agent only serves observations; launches are not routed here.
		DefaultAgent:       "",
		Catalog:            execution,
		Executor:           hostlink.NewLaunchExecutor(hostlink.LaunchExecutorOptions{Execution: execution}),
		Observer:           observer,
		ResumeLookup:       link,
		Invalidator:        link,
		ProbeResetter:      link,
		ValidateRemotePath: session.ValidateRemotePath,
	})
	//coverage:exempt runs only if the integrated drivers disagree with the launch ports, which application tests forbid
	if err != nil {
		return nil, fmt.Errorf("compose task launcher: %w", err)
	}
	service := app.New(app.Options{
		Execution:     hostlink.NewHostExecution(execution),
		Observer:      observer,
		TaskLauncher:  launcher,
		Registrations: agent.Registrations(),
	})
	link.service = service
	return service, nil
}

// observeApplication adapts the application's concrete local observation to
// the domain observation the agent protocol serves.
func observeApplication(service *app.Service) func(context.Context, bool) domainagent.Observation {
	return func(ctx context.Context, full bool) domainagent.Observation {
		return service.ReadLocalObservation(ctx, full)
	}
}

// agentRelaySink composes the agent's idempotent relay-write sink lazily so
// an unresolvable state path cannot prevent the observation service — the
// agent's other responsibility — from starting at all.
func agentRelaySink() *relay.LazySink {
	return relay.NewLazySink(func() (*relay.Sink, error) {
		path, err := relay.WriteLogPath(relay.AgentScope)
		if err != nil {
			return nil, err //nolint:wrapcheck // transparent state-path contract
		}
		return relay.NewFileSink(path, agmsg.LocalRelayTransport{})
	})
}

// agentRelaySession composes the host-owned Publisher for one relay stream.
// Its cursor is agent-scoped even when panemux also runs on this machine; the
// server's own-host publisher uses the separate server scope.
func agentRelaySession(_ context.Context, team string, transport relay.RelayTransport) (RelaySession, error) {
	path, err := relay.OutboxCursorPath(relay.AgentScope)
	if err != nil {
		return nil, fmt.Errorf("resolve relay outbox cursor path: %w", err)
	}
	local := agmsg.LocalRelayTransport{}
	publisher, err := relay.NewPublisher(relay.PublisherConfig{
		Team: team, Outbox: local, Writer: local, Transport: transport,
		Store: relay.FileCursorStore{Path: path},
	})
	if err != nil {
		return nil, fmt.Errorf("compose relay publisher: %w", err)
	}
	return publisher, nil
}

func agentRelayMembers(ctx context.Context, team string) ([]string, error) {
	return (agmsg.LocalRelayTransport{}).Members(ctx, team) //nolint:wrapcheck // transparent composition seam
}

func runCommand(version string) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if len(os.Args) != 2 {
		return errors.New("usage: panemux-agent version|start|stop")
	}
	var err error
	switch os.Args[1] {
	case versionCommand:
		err = json.NewEncoder(os.Stdout).Encode(struct {
			Version  string `json:"version"`
			Protocol int    `json:"protocol"`
		}{version, Protocol})
	case startCommand:
		startCtx, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		var path string
		path, err = startAgent(startCtx)
		if err == nil {
			err = json.NewEncoder(os.Stdout).Encode(struct {
				Socket string `json:"socket"`
			}{path})
		}
	case stopCommand:
		stopCtx, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		err = stopAgent(stopCtx)
	case serveCommand:
		service, serviceErr := newObservationService()
		//coverage:exempt the integrated launch registrations are contract-tested; this guard only reports inconsistency
		if serviceErr != nil {
			return serviceErr
		}
		defer service.Close()
		err = ServeLocal(ctx, NewServer(ServerOptions{
			Collect:    observeApplication(service),
			Write:      agentRelaySink().Write,
			Members:    agentRelayMembers,
			StartRelay: agentRelaySession,
		}))
	default:
		return errors.New("unknown agent operation")
	}
	if err != nil {
		return fmt.Errorf("panemux-agent: %w", err)
	}
	return nil
}
