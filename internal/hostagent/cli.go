package hostagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/app"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/homedir"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
	"panemux/internal/session"
)

const versionCommand = "version"
const startCommand = "start"
const stopCommand = "stop"
const serveCommand = "__serve"

var startAgent = Start
var stopAgent = Stop

func boardWriteHome() (string, error) {
	home, err := homedir.Dir()
	if err != nil {
		return "", fmt.Errorf("agent agmsg home directory: %w", err)
	}
	if !filepath.IsAbs(home) {
		return "", errors.New("agent agmsg home directory must be absolute")
	}
	return home, nil
}

func boardWriteStatePath() (string, error) {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := homedir.Dir()
		if err != nil {
			return "", fmt.Errorf("agent state home directory: %w", err)
		}
		base = filepath.Join(home, ".local", "state")
	}
	if !filepath.IsAbs(base) {
		return "", errors.New("agent state home directory must be absolute")
	}
	return filepath.Join(base, "panemux", "agent", "board-writes.json"), nil
}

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
		writer := newDefaultBoardWriteHandler(boardWriteStatePath, boardWriteHome)
		err = ServeLocal(ctx, NewServer(ServerOptions{Collect: observeApplication(service), Write: writer.Write}))
	default:
		return errors.New("unknown agent operation")
	}
	if err != nil {
		return fmt.Errorf("panemux-agent: %w", err)
	}
	return nil
}
