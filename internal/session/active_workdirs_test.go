package session

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/adapters/paneagents"
	"panemux/internal/agent"
	"panemux/internal/ports"
)

func testPaneAgentResolver() paneagents.Resolver {
	return paneagents.NewResolver(
		func(command string) (string, bool) {
			definition, ok := agent.MatchInteractiveSession(command)
			return string(definition.ID), ok
		},
		agent.DriverRegistrations(),
	)
}

// activeRemoteWorkdirs is the test-only composition of the terminal
// observation with the agent-observation adapter. Production reaches the same
// pair through GetActiveWorkdirs; keeping the seam explicit here lets the
// remote command-sequence tests exercise it without putting agent knowledge
// back into internal/session.
func activeRemoteWorkdirs(runner sshSessionRunner, logScope, baseCWD string, rootPID int) ([]string, error) {
	run := runner.Output
	out, err := run(sshListProcessesCmd)
	if err != nil {
		return nil, err
	}
	processes, err := parsePSOutput(append([]byte("PID PPID COMMAND\n"), out...))
	if err != nil {
		return nil, err
	}
	return testPaneAgentResolver().ResolveActiveWorkdirs(ports.ActiveWorkdirObservation{
		RootPID:   rootPID,
		BaseCWD:   baseCWD,
		Host:      remoteWorkdirHost{run: run, logScope: logScope},
		LogScope:  logScope,
		CWDOf:     func(pid int) (string, error) { return remotePIDCWD(run, pid) },
		Processes: processes,
	})
}

func activeRemoteWorkdirsFromSessionFactory(
	newRunner func() (sshSessionRunner, error),
	logScope, baseCWD string,
) ([]string, error) {
	rootRunner, err := newRunner()
	if err != nil {
		return nil, fmt.Errorf("new ssh session for remote shell pid: %w", err)
	}
	defer rootRunner.Close()
	rootPID, err := remoteShellPID(rootRunner)
	if err != nil {
		return nil, err
	}
	observation, err := remoteActiveWorkdirObservation(newRunner, logScope, baseCWD, rootPID)
	if err != nil {
		return nil, err
	}
	return testPaneAgentResolver().ResolveActiveWorkdirs(observation)
}

func tmuxSSHActiveWorkdirs(runner sshSessionRunner, logScope, tmuxSession string) ([]string, error) {
	out, err := runner.Output(
		fmt.Sprintf(
			"tmux display-message -p -t '%s' '#{pane_pid}\t#{pane_current_path}'",
			tmuxSession,
		),
	)
	if err != nil {
		return nil, fmt.Errorf("tmux pane info over ssh: %w", err)
	}
	panePID, baseCWD, err := parseRemoteTmuxPaneInfo(out)
	if err != nil {
		return nil, err
	}
	return activeRemoteWorkdirs(runner, logScope, baseCWD, panePID)
}

func tmuxSSHActiveWorkdirsFromSessionFactory(
	newRunner func() (sshSessionRunner, error),
	logScope, tmuxSession string,
) ([]string, error) {
	paneRunner, err := newRunner()
	if err != nil {
		return nil, fmt.Errorf("new ssh session for active tmux pane info: %w", err)
	}
	defer paneRunner.Close()
	out, err := paneRunner.Output(
		fmt.Sprintf(
			"tmux display-message -p -t '%s' '#{pane_pid}\t#{pane_current_path}'",
			tmuxSession,
		),
	)
	if err != nil {
		return nil, fmt.Errorf("tmux pane info over ssh: %w", err)
	}
	panePID, baseCWD, err := parseRemoteTmuxPaneInfo(out)
	if err != nil {
		return nil, err
	}
	observation, err := remoteActiveWorkdirObservation(newRunner, logScope, baseCWD, panePID)
	if err != nil {
		return nil, err
	}
	return testPaneAgentResolver().ResolveActiveWorkdirs(observation)
}

type recordingActiveWorkdirResolver struct { //nolint:govet // fieldalignment: test-only fields are grouped by use
	observation ports.ActiveWorkdirObservation
	cwds        []string
}

func (r *recordingActiveWorkdirResolver) ResolveActiveWorkdirs(
	observation ports.ActiveWorkdirObservation,
) ([]string, error) {
	r.observation = observation
	return r.cwds, nil
}

func TestResolveObservedActiveWorkdirs_NilResolverReportsNoActivity(t *testing.T) {
	previous := currentActiveWorkdirResolver()
	SetActiveWorkdirResolver(nil)
	t.Cleanup(func() { SetActiveWorkdirResolver(previous) })

	cwds, err := resolveObservedActiveWorkdirs(ports.ActiveWorkdirObservation{})
	require.NoError(t, err)
	assert.Empty(t, cwds)
}

func TestResolveObservedActiveWorkdirs_DelegatesTheObservation(t *testing.T) {
	previous := currentActiveWorkdirResolver()
	resolver := &recordingActiveWorkdirResolver{cwds: []string{"/workspace/user/project"}}
	SetActiveWorkdirResolver(resolver)
	t.Cleanup(func() { SetActiveWorkdirResolver(previous) })

	observation := ports.ActiveWorkdirObservation{
		RootPID:  220,
		BaseCWD:  "/workspace/user/project",
		LogScope: "test observation",
		Processes: []ports.PaneProcess{
			{PID: 220, PPID: 1, Command: "sh"},
		},
	}
	cwds, err := resolveObservedActiveWorkdirs(observation)
	require.NoError(t, err)
	assert.Equal(t, resolver.cwds, cwds)
	assert.Equal(t, observation.RootPID, resolver.observation.RootPID)
	assert.Equal(t, observation.BaseCWD, resolver.observation.BaseCWD)
	assert.Equal(t, observation.LogScope, resolver.observation.LogScope)
	assert.Equal(t, observation.Processes, resolver.observation.Processes)
}
