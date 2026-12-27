package paneagents

import (
	"errors"
	"iter"
	"testing"

	"panemux/internal/agent"
	"panemux/internal/ports"
)

func registryResolver() Resolver {
	return NewResolver(
		func(command string) (string, bool) {
			definition, ok := agent.MatchInteractiveSession(command)
			return string(definition.ID), ok
		},
		agent.DriverRegistrations(),
	)
}

type stubWorkdirHost struct{}

func (stubWorkdirHost) HostKey() string { return "" }
func (stubWorkdirHost) ReadProcessFiles(string, string, int) ([]ports.WorkdirHostFile, error) {
	return nil, nil
}
func (stubWorkdirHost) HomeSubdirFileDirs(ports.HomeSubdirFileLookup) iter.Seq[ports.WorkdirPath] {
	return func(func(ports.WorkdirPath) bool) {}
}
func (stubWorkdirHost) ListFileNames(ports.WorkdirPath, string) ([]string, error) { return nil, nil }
func (stubWorkdirHost) CachedFileCWD(ports.WorkdirLogRead) (string, error)        { return "", nil }
func (stubWorkdirHost) OpenFiles(int) ([]string, error)                           { return nil, nil }
func (stubWorkdirHost) OpenHomeFiles(int, string) ([]string, error)               { return nil, nil }
func (stubWorkdirHost) Processes() ([]ports.WorkdirProcess, error)                { return nil, nil }
func (stubWorkdirHost) ReadFile(ports.WorkdirPath) ([]byte, error)                { return nil, nil }
func (stubWorkdirHost) FileExists(ports.WorkdirPath) (bool, error)                { return false, nil }
func (stubWorkdirHost) SQLiteScalar(ports.WorkdirPath, string) (string, error)    { return "", nil }

func TestResolveActiveWorkdirsFallsBackToTheNewestChangedDescendantCWD(t *testing.T) {
	obs := ports.ActiveWorkdirObservation{
		RootPID: 100,
		BaseCWD: "/workspace/user/project",
		Host:    stubWorkdirHost{},
		Processes: []ports.PaneProcess{
			{PID: 100, PPID: 1, Command: "/bin/zsh"},
			{PID: 120, PPID: 100, Command: "node /usr/lib/node_modules/@anthropic-ai/claude-code/cli.js"},
			{PID: 121, PPID: 120, Command: "sh"},
		},
		CWDOf: func(pid int) (string, error) {
			switch pid {
			case 120:
				return "/workspace/user/project", nil
			case 121:
				return "/workspace/user/project-worktree", nil
			default:
				return "", errors.New("unknown pid")
			}
		},
	}

	got, err := registryResolver().ResolveActiveWorkdirs(obs)
	if err != nil {
		t.Fatalf("ResolveActiveWorkdirs: %v", err)
	}
	if len(got) != 1 || got[0] != "/workspace/user/project-worktree" {
		t.Fatalf("ResolveActiveWorkdirs = %#v, want the changed descendant cwd", got)
	}
}

func TestResolveActiveWorkdirsDoesNotResolveLazyBaseCWDWithoutAnAgent(t *testing.T) {
	calls := 0
	obs := ports.ActiveWorkdirObservation{
		RootPID: 100,
		BaseCWDOf: func() (string, error) {
			calls++
			return "", errors.New("must not be read")
		},
		Host: stubWorkdirHost{},
		Processes: []ports.PaneProcess{
			{PID: 100, PPID: 1, Command: "/bin/zsh"},
		},
		CWDOf: func(int) (string, error) { return "", errors.New("must not be read") },
	}

	got, err := registryResolver().ResolveActiveWorkdirs(obs)
	if err != nil {
		t.Fatalf("ResolveActiveWorkdirs: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ResolveActiveWorkdirs = %#v, want no workdirs", got)
	}
	if calls != 0 {
		t.Fatalf("lazy base cwd read %d times without an agent, want 0", calls)
	}
}

func TestResolveActiveWorkdirsResolvesLazyBaseCWDOnce(t *testing.T) {
	calls := 0
	obs := ports.ActiveWorkdirObservation{
		RootPID: 100,
		BaseCWDOf: func() (string, error) {
			calls++
			return "/workspace/user/project", nil
		},
		Host: stubWorkdirHost{},
		Processes: []ports.PaneProcess{
			{PID: 100, PPID: 1, Command: "/bin/zsh"},
			{PID: 120, PPID: 100, Command: "claude"},
		},
		CWDOf: func(pid int) (string, error) {
			if pid != 120 {
				return "", errors.New("unknown pid")
			}
			return "/workspace/user/project-worktree", nil
		},
	}

	got, err := registryResolver().ResolveActiveWorkdirs(obs)
	if err != nil {
		t.Fatalf("ResolveActiveWorkdirs: %v", err)
	}
	if len(got) != 1 || got[0] != "/workspace/user/project-worktree" {
		t.Fatalf("ResolveActiveWorkdirs = %#v, want the changed agent cwd", got)
	}
	if calls != 1 {
		t.Fatalf("lazy base cwd read %d times, want 1", calls)
	}
}

func TestResolveActiveWorkdirsReturnsLazyBaseCWDErrors(t *testing.T) {
	want := errors.New("base cwd failed")
	obs := ports.ActiveWorkdirObservation{
		RootPID: 100,
		BaseCWDOf: func() (string, error) {
			return "", want
		},
		Host: stubWorkdirHost{},
		Processes: []ports.PaneProcess{
			{PID: 100, PPID: 1, Command: "claude"},
		},
		CWDOf: func(int) (string, error) { return "", errors.New("must not be read") },
	}

	_, err := registryResolver().ResolveActiveWorkdirs(obs)
	if !errors.Is(err, want) {
		t.Fatalf("ResolveActiveWorkdirs error = %v, want %v", err, want)
	}
}

func TestZeroResolverMatchesNoAgent(t *testing.T) {
	got, err := (Resolver{}).ResolveActiveWorkdirs(ports.ActiveWorkdirObservation{
		RootPID: 100,
		Host:    stubWorkdirHost{},
		Processes: []ports.PaneProcess{
			{PID: 100, PPID: 1, Command: "claude"},
		},
		CWDOf: func(int) (string, error) { return "", errors.New("must not be read") },
	})
	if err != nil {
		t.Fatalf("ResolveActiveWorkdirs: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ResolveActiveWorkdirs = %#v, want no workdirs", got)
	}
}

func TestResolveActiveWorkdirsReturnsInitialLazyBaseCWDErrors(t *testing.T) {
	want := errors.New("base cwd failed")
	_, err := registryResolver().ResolveActiveWorkdirs(ports.ActiveWorkdirObservation{
		RootPID:  100,
		LogScope: "test pane",
		BaseCWDOf: func() (string, error) {
			return "", want
		},
		Host:  stubWorkdirHost{},
		CWDOf: func(int) (string, error) { return "", errors.New("must not be read") },
	})
	if !errors.Is(err, want) {
		t.Fatalf("ResolveActiveWorkdirs error = %v, want %v", err, want)
	}
}

type failingWorkdirResolver struct{ err error }

func (r failingWorkdirResolver) Locate(ports.WorkdirHost, int) (ports.WorkdirSession, bool, error) {
	return ports.WorkdirSession{}, false, r.err
}

func (failingWorkdirResolver) Workdirs(ports.WorkdirHost, ports.WorkdirSession) ([]string, error) {
	return nil, errors.New("must not be reached")
}

func TestResolveActiveWorkdirsFallsBackWhenSessionLookupFails(t *testing.T) {
	lookupErr := errors.New("session lookup failed")
	resolver := NewResolver(
		func(command string) (string, bool) {
			if command == "test-agent" {
				return "test", true
			}
			return "", false
		},
		[]ports.AgentRegistration{{
			ID:              "test",
			Workdir:         true,
			WorkdirResolver: failingWorkdirResolver{err: lookupErr},
		}},
	)
	obs := ports.ActiveWorkdirObservation{
		RootPID:  100,
		BaseCWD:  "/workspace/user/project",
		LogScope: "test pane",
		Host:     stubWorkdirHost{},
		Processes: []ports.PaneProcess{
			{PID: 120, PPID: 100, Command: "test-agent"},
		},
		CWDOf: func(pid int) (string, error) {
			if pid != 120 {
				return "", errors.New("unknown pid")
			}
			return "/workspace/user/project-worktree", nil
		},
	}

	got, err := resolver.ResolveActiveWorkdirs(obs)
	if err != nil {
		t.Fatalf("ResolveActiveWorkdirs: %v", err)
	}
	if len(got) != 1 || got[0] != "/workspace/user/project-worktree" {
		t.Fatalf("ResolveActiveWorkdirs = %#v, want the descendant fallback cwd", got)
	}
}
