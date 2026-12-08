package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"panemux/internal/hostagent"
	"panemux/internal/tasks"
)

const versionCommand = "version"
const startCommand = "start"
const stopCommand = "stop"

var version = "dev"
var exitProcess = os.Exit
var startAgent = hostagent.Start
var stopAgent = hostagent.Stop

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		exitProcess(exitCode(err))
	}
}

func exitCode(err error) int {
	if errors.Is(err, hostagent.ErrAlreadyRunning) {
		return hostagent.AlreadyRunningExitCode
	}
	return 1
}

func run() error {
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
		}{version, hostagent.Protocol})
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
	case "__serve":
		service := tasks.New(tasks.Options{})
		defer service.Close()
		err = hostagent.ServeLocal(ctx, hostagent.NewServer(hostagent.ServerOptions{Collect: service.ReadLocalObservation}))
	default:
		return errors.New("unknown agent operation")
	}
	if err != nil {
		return fmt.Errorf("panemux-agent: %w", err)
	}
	return nil
}
