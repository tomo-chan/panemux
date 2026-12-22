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
	"panemux/internal/hostexec"
	"panemux/internal/tasks"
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

func exitCode(err error) int {
	if errors.Is(err, ErrAlreadyRunning) {
		return AlreadyRunningExitCode
	}
	return 1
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
		execution := hostexec.New(hostexec.Options{})
		service := tasks.New(tasks.Options{
			Execution: execution,
			Observer: hostlink.New(hostlink.Options{
				Registrations: agent.Registrations(),
				Execution:     execution,
			}),
		})
		defer service.Close()
		err = ServeLocal(ctx, NewServer(ServerOptions{Collect: service.ReadLocalObservation}))
	default:
		return errors.New("unknown agent operation")
	}
	if err != nil {
		return fmt.Errorf("panemux-agent: %w", err)
	}
	return nil
}
