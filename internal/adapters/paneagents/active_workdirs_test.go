package paneagents

import (
	"bytes"
	"errors"
	"iter"
	"log"
	"strings"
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

func captureResolverLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := log.Writer()
	previousFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(previous)
		log.SetFlags(previousFlags)
	})
	return &buf
}

func testAgentResolver(resolver ports.WorkdirResolver) Resolver {
	return NewResolver(
		func(command string) (string, bool) {
			if command == "test-agent" {
				return "test", true
			}
			return "", false
		},
		[]ports.AgentRegistration{{
			ID:              "test",
			Workdir:         true,
			WorkdirResolver: resolver,
		}},
	)
}

func testAgentObservation(cwd string) ports.ActiveWorkdirObservation {
	return ports.ActiveWorkdirObservation{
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
			return cwd, nil
		},
	}
}

func assertLogContains(t *testing.T, logged *bytes.Buffer, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		if !strings.Contains(logged.String(), fragment) {
			t.Fatalf("log %q does not contain %q", logged.String(), fragment)
		}
	}
}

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

func TestResolveActiveWorkdirsFallsBackToTheHighestPIDChangedDescendantCWD(t *testing.T) {
	resolver := testAgentResolver(staticWorkdirResolver{})
	obs := testAgentObservation("/workspace/user/project")
	obs.Processes = append(obs.Processes,
		ports.PaneProcess{PID: 130, PPID: 120, Command: "sh"},
		ports.PaneProcess{PID: 131, PPID: 120, Command: "sh"},
	)
	obs.CWDOf = func(pid int) (string, error) {
		switch pid {
		case 120:
			return "/workspace/user/project", nil
		case 130:
			return "/workspace/user/older-worktree", nil
		case 131:
			return "/workspace/user/newer-worktree", nil
		default:
			return "", errors.New("unknown pid")
		}
	}

	got, err := resolver.ResolveActiveWorkdirs(obs)
	if err != nil {
		t.Fatalf("ResolveActiveWorkdirs: %v", err)
	}
	if len(got) != 1 || got[0] != "/workspace/user/newer-worktree" {
		t.Fatalf("ResolveActiveWorkdirs = %#v, want the highest-PID changed descendant cwd", got)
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
	resolver := testAgentResolver(failingWorkdirResolver{err: lookupErr})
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

	logged := captureResolverLog(t)
	got, err := resolver.ResolveActiveWorkdirs(obs)
	if err != nil {
		t.Fatalf("ResolveActiveWorkdirs: %v", err)
	}
	if len(got) != 1 || got[0] != "/workspace/user/project-worktree" {
		t.Fatalf("ResolveActiveWorkdirs = %#v, want the descendant fallback cwd", got)
	}
	assertLogContains(t, logged,
		"test pane resolving active workdirs",
		"test pane selected interactive agent pid=120 command=\"test-agent\"",
		"test pane interactive agent session workdir lookup failed: session lookup failed",
		"test pane descendant cwd candidate pid=120 cwd=\"/workspace/user/project-worktree\"",
		"test pane descendant cwd scan selected",
	)
}

type staticWorkdirResolver struct {
	cwds  []string
	found bool
}

func (r staticWorkdirResolver) Locate(ports.WorkdirHost, int) (ports.WorkdirSession, bool, error) {
	return ports.WorkdirSession{SessionID: "session-1"}, r.found, nil
}

func (r staticWorkdirResolver) Workdirs(ports.WorkdirHost, ports.WorkdirSession) ([]string, error) {
	return r.cwds, nil
}

type partialLocateErrorWorkdirResolver struct{ err error }

func (r partialLocateErrorWorkdirResolver) Locate(ports.WorkdirHost, int) (ports.WorkdirSession, bool, error) {
	return ports.WorkdirSession{SessionID: "session-1"}, true, r.err
}

func (partialLocateErrorWorkdirResolver) Workdirs(ports.WorkdirHost, ports.WorkdirSession) ([]string, error) {
	return []string{"/workspace/user/session-worktree"}, nil
}

type partialErrorWorkdirResolver struct{ err error }

func (r partialErrorWorkdirResolver) Locate(ports.WorkdirHost, int) (ports.WorkdirSession, bool, error) {
	return ports.WorkdirSession{SessionID: "session-1"}, true, nil
}

func (r partialErrorWorkdirResolver) Workdirs(ports.WorkdirHost, ports.WorkdirSession) ([]string, error) {
	return []string{"/workspace/user/session-worktree"}, r.err
}

func TestResolveActiveWorkdirsIgnoresALocatedSessionReturnedWithAnError(t *testing.T) {
	lookupErr := errors.New("session locate failed")
	resolver := testAgentResolver(partialLocateErrorWorkdirResolver{err: lookupErr})
	obs := testAgentObservation("/workspace/user/project-worktree")

	got, err := resolver.ResolveActiveWorkdirs(obs)
	if err != nil {
		t.Fatalf("ResolveActiveWorkdirs: %v", err)
	}
	if len(got) != 1 || got[0] != "/workspace/user/project-worktree" {
		t.Fatalf("ResolveActiveWorkdirs = %#v, want the descendant fallback rather than a session located with an error", got)
	}
}

func TestResolveActiveWorkdirsIgnoresSessionWorkdirsReturnedWithAnError(t *testing.T) {
	lookupErr := errors.New("session workdir read failed")
	resolver := testAgentResolver(partialErrorWorkdirResolver{err: lookupErr})
	obs := testAgentObservation("/workspace/user/project-worktree")
	logged := captureResolverLog(t)

	got, err := resolver.ResolveActiveWorkdirs(obs)
	if err != nil {
		t.Fatalf("ResolveActiveWorkdirs: %v", err)
	}
	if len(got) != 1 || got[0] != "/workspace/user/project-worktree" {
		t.Fatalf("ResolveActiveWorkdirs = %#v, want the descendant fallback rather than workdirs returned with an error", got)
	}
	assertLogContains(t, logged,
		"test pane interactive agent session workdir lookup failed: session workdir read failed",
	)
}

func TestResolveActiveWorkdirsLogsSessionDataResolution(t *testing.T) {
	resolver := testAgentResolver(staticWorkdirResolver{
		found: true,
		cwds:  []string{"/workspace/user/project-worktree"},
	})
	obs := testAgentObservation("/workspace/user/project")
	logged := captureResolverLog(t)

	got, err := resolver.ResolveActiveWorkdirs(obs)
	if err != nil {
		t.Fatalf("ResolveActiveWorkdirs: %v", err)
	}
	if len(got) != 1 || got[0] != "/workspace/user/project-worktree" {
		t.Fatalf("ResolveActiveWorkdirs = %#v, want the session workdir", got)
	}
	assertLogContains(t, logged,
		"test pane resolving active workdirs",
		"test pane selected interactive agent pid=120 command=\"test-agent\"",
		"test pane resolved active workdirs from interactive agent session data",
	)
}

func TestResolveActiveWorkdirsLogsDescendantFallbackWithoutSessionData(t *testing.T) {
	resolver := testAgentResolver(staticWorkdirResolver{})
	obs := testAgentObservation("/workspace/user/project-worktree")
	logged := captureResolverLog(t)

	got, err := resolver.ResolveActiveWorkdirs(obs)
	if err != nil {
		t.Fatalf("ResolveActiveWorkdirs: %v", err)
	}
	if len(got) != 1 || got[0] != "/workspace/user/project-worktree" {
		t.Fatalf("ResolveActiveWorkdirs = %#v, want the descendant fallback cwd", got)
	}
	assertLogContains(t, logged,
		"test pane no interactive agent session workdir found; falling back to descendant cwd scan",
		"test pane descendant cwd scan selected",
	)
}

func TestResolveActiveWorkdirsLogsWhenDescendantScanKeepsTheBaseCWD(t *testing.T) {
	resolver := testAgentResolver(staticWorkdirResolver{})
	obs := testAgentObservation("")
	obs.CWDOf = func(int) (string, error) { return "", errors.New("cwd unavailable") }
	logged := captureResolverLog(t)

	got, err := resolver.ResolveActiveWorkdirs(obs)
	if err != nil {
		t.Fatalf("ResolveActiveWorkdirs: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ResolveActiveWorkdirs = %#v, want no override", got)
	}
	assertLogContains(t, logged,
		"test pane descendant cwd scan found no override; keeping base_cwd",
	)
}

func TestResolveActiveWorkdirsLogsWhenNoAgentIsFound(t *testing.T) {
	logged := captureResolverLog(t)
	got, err := testAgentResolver(staticWorkdirResolver{}).ResolveActiveWorkdirs(ports.ActiveWorkdirObservation{
		RootPID:  100,
		BaseCWD:  "/workspace/user/project",
		LogScope: "test pane",
		Host:     stubWorkdirHost{},
		Processes: []ports.PaneProcess{
			{PID: 100, PPID: 1, Command: "/bin/zsh"},
		},
		CWDOf: func(int) (string, error) { return "", errors.New("must not be read") },
	})
	if err != nil {
		t.Fatalf("ResolveActiveWorkdirs: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ResolveActiveWorkdirs = %#v, want no workdirs", got)
	}
	assertLogContains(t, logged,
		"test pane resolving active workdirs",
		"test pane no interactive agent process found beneath root_pid=100",
	)
}

func TestDescendantCWDFallbackSkipsUnreadableAndEmptyCWDs(t *testing.T) {
	type unusableCWDCase struct { //nolint:govet // fieldalignment: test-only table fields are grouped by use
		name string
		cwd  string
		err  error
	}
	for _, tc := range []unusableCWDCase{
		{name: "unreadable", cwd: "/workspace/user/unreadable", err: errors.New("cwd unreadable")},
		{name: "empty", cwd: "", err: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolver := testAgentResolver(staticWorkdirResolver{})
			obs := testAgentObservation("/workspace/user/project")
			obs.Processes = append(obs.Processes, ports.PaneProcess{PID: 130, PPID: 120, Command: "sh"})
			obs.CWDOf = func(pid int) (string, error) {
				switch pid {
				case 120:
					return "/workspace/user/project", nil
				case 130:
					return tc.cwd, tc.err
				default:
					return "", errors.New("unknown pid")
				}
			}

			got, err := resolver.ResolveActiveWorkdirs(obs)
			if err != nil {
				t.Fatalf("ResolveActiveWorkdirs: %v", err)
			}
			if len(got) != 1 || got[0] != "/workspace/user/project" {
				t.Fatalf("ResolveActiveWorkdirs = %#v, want the agent cwd after skipping the unusable descendant", got)
			}
		})
	}
}
