package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/ports"
)

const (
	testAgent       = "first"
	testOtherAgent  = "second"
	testSession     = "session-one"
	testTmuxSession = "task-1234abcd"
	testHeredocTag  = "0123456789abcdef0123456789abcdef"
)

type fakeLaunchDriver struct {
	newErr    error
	refusals  map[string]string
	sessionID string
	tmux      string
	command   string
}

func (d fakeLaunchDriver) NewSession(io.Reader) (string, string, error) {
	return d.sessionID, d.tmux, d.newErr
}
func (d fakeLaunchDriver) ValidNewSessionID(id string) bool { return id == d.sessionID }
func (d fakeLaunchDriver) NewCommand() string {
	if d.command != "" {
		return d.command
	}
	return `run='exec "$2" -- "$1"'`
}
func (d fakeLaunchDriver) LaunchNote() string                { return "" }
func (d fakeLaunchDriver) LaunchRefusals() map[string]string { return d.refusals }

type fakeResumeDriver struct {
	refusals map[string]string
	command  string
	invalid  bool
}

func (d fakeResumeDriver) ValidResumeSessionID(id string) bool {
	return !d.invalid && strings.HasPrefix(id, "session-")
}
func (d fakeResumeDriver) TmuxSessionFor(string) string { return testTmuxSession }
func (d fakeResumeDriver) ResumeCommand() string {
	if d.command != "" {
		return d.command
	}
	return `resume='exec "$2" -- "$3"'`
}
func (d fakeResumeDriver) ResumeRefusals() map[string]string { return d.refusals }

var errUnknownTestHost = errors.New("unknown host")

type fakeCatalog struct{ err error }

func (c fakeCatalog) ValidateHost(host string) error {
	if host == "" || host == "build-box" {
		return nil
	}
	if c.err != nil {
		return c.err
	}
	return errUnknownTestHost
}

type fakeExecutor struct {
	err     error
	out     []byte
	scripts []string
	hosts   []string
	mu      sync.Mutex
}

func (e *fakeExecutor) RunLaunch(_ context.Context, host, script string) ([]byte, error) {
	e.mu.Lock()
	e.scripts = append(e.scripts, script)
	e.hosts = append(e.hosts, host)
	e.mu.Unlock()
	return e.out, e.err
}

func (e *fakeExecutor) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.scripts)
}

func (e *fakeExecutor) lastScript() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.scripts[len(e.scripts)-1]
}

type fakeObserver struct {
	probe    ports.CLIProbeResult
	reprobes []string
}

func (o *fakeObserver) Collect(context.Context, string, ports.HostCollectionMode) (ports.HostCollection, error) {
	return ports.HostCollection{}, errors.New("unexpected collection")
}
func (o *fakeObserver) StartProbe(string)                    {}
func (o *fakeObserver) Reprobe(host string)                  { o.reprobes = append(o.reprobes, host) }
func (o *fakeObserver) CLIProbe(string) ports.CLIProbeResult { return o.probe }
func (o *fakeObserver) RetainHosts([]string)                 {}
func (o *fakeObserver) CancelProbes()                        {}
func (o *fakeObserver) WaitForProbes()                       {}

type fakeResumeLookup struct {
	err      error
	lastTmux string
	target   ports.ResumeTarget
	calls    int
	found    bool
}

func (l *fakeResumeLookup) FindResumeTarget(
	_ context.Context, _, _, _, tmuxSession string,
) (ports.ResumeTarget, bool, error) {
	l.calls++
	l.lastTmux = tmuxSession
	return l.target, l.found, l.err
}

func testRegistrations() []ports.AgentRegistration {
	return []ports.AgentRegistration{{
		ID:     testAgent,
		Launch: fakeLaunchDriver{sessionID: testSession, tmux: testTmuxSession},
		Resume: fakeResumeDriver{},
	}, {
		ID:     testOtherAgent,
		Launch: fakeLaunchDriver{sessionID: "", tmux: "task-other00"},
	}}
}

func validPath(_, path string) error {
	if path == "" {
		return errors.New("path is empty")
	}
	return nil
}

type fakeInvalidator struct{ hosts []string }

func (i *fakeInvalidator) InvalidateObservation(host string) { i.hosts = append(i.hosts, host) }

func newTestLauncher(t *testing.T, executor *fakeExecutor, lookup *fakeResumeLookup) *TaskLauncher {
	t.Helper()
	if executor == nil {
		executor = &fakeExecutor{out: []byte("::panemux-launch ok\n")}
	}
	if lookup == nil {
		lookup = &fakeResumeLookup{found: true, target: ports.ResumeTarget{CWD: "/workspace/user/project"}}
	}
	launcher, err := NewTaskLauncher(TaskLauncherOptions{
		Registrations: testRegistrations(),
		DefaultAgent:  testAgent,
		Catalog:       fakeCatalog{},
		Executor:      executor,
		Observer: &fakeObserver{probe: ports.CLIProbeResult{
			Current: true, Found: map[string]bool{testAgent: true, testOtherAgent: true},
		}},
		ResumeLookup:       lookup,
		Invalidator:        &fakeInvalidator{},
		ValidateRemotePath: validPath,
		Rand:               bytes.NewReader(bytes.Repeat([]byte{0xab}, 32)),
	})
	require.NoError(t, err)
	return launcher
}

type launchTableCase struct {
	wantErr     error
	req         LaunchRequest
	name        string
	wantCode    string
	probe       ports.CLIProbeResult
	out         []byte
	wantScript  bool
	wantReprobe bool
}

func launchTableCases() []launchTableCase {
	return []launchTableCase{
		{
			name: "success", wantScript: true,
			req: LaunchRequest{CWD: "/workspace/user/project", Prompt: " fix the tests\n"},
		},
		{
			name: "unknown agent", wantErr: ErrInvalidLaunch,
			req: LaunchRequest{Agent: "missing", CWD: "/w", Prompt: "go"},
		},
		{
			name: "unknown host", wantErr: errUnknownTestHost,
			req: LaunchRequest{Host: "missing", CWD: "/w", Prompt: "go"},
		},
		{
			name: "empty prompt", wantErr: ErrInvalidLaunch,
			req: LaunchRequest{CWD: "/w", Prompt: " \n"},
		},
		{
			name: "relative cwd", wantErr: ErrInvalidLaunch,
			req: LaunchRequest{CWD: "relative", Prompt: "go"},
		},
		{
			name: "cli missing", req: LaunchRequest{CWD: "/w", Prompt: "go"},
			probe:       ports.CLIProbeResult{Current: true, Found: map[string]bool{testAgent: false}},
			wantCode:    "no-" + testAgent,
			wantReprobe: true,
		},
		{
			name: "host refusal", req: LaunchRequest{CWD: "/w", Prompt: "go"},
			out:        []byte("::panemux-launch error tmux-exists\n"),
			wantCode:   RefusedTmuxExists,
			wantScript: true,
		},
	}
}

func TestTaskLauncher_LaunchTable(t *testing.T) {
	for _, tt := range launchTableCases() {
		t.Run(tt.name, func(t *testing.T) {
			executor, observer, launcher := newLaunchTableLauncher(t, tt)

			got, err := launcher.Launch(context.Background(), tt.req)

			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else if tt.wantCode == "" {
				require.NoError(t, err)
			}
			if tt.wantCode != "" {
				var launchErr *LaunchError
				require.ErrorAs(t, err, &launchErr)
				assert.Equal(t, tt.wantCode, launchErr.Code)
			}
			if !tt.wantScript {
				assert.Equal(t, 0, executor.count())
			} else {
				require.Equal(t, 1, executor.count())
				if tt.wantErr == nil && tt.wantCode == "" {
					want := Launched{
						TaskID:    "local:" + testAgent + ":" + testSession,
						SessionID: testSession, TmuxSession: testTmuxSession,
					}
					assert.Equal(t, want, got)
				}
			}
			assert.Equal(t, tt.wantReprobe, len(observer.reprobes) == 1)
		})
	}
}

func newLaunchTableLauncher(t *testing.T, tt launchTableCase) (*fakeExecutor, *fakeObserver, *TaskLauncher) {
	t.Helper()
	executor := &fakeExecutor{out: tt.out}
	if executor.out == nil {
		executor.out = []byte("::panemux-launch ok\n")
	}
	observer := &fakeObserver{probe: tt.probe}
	if !tt.probe.Current && tt.probe.Found == nil {
		observer.probe = ports.CLIProbeResult{
			Current: true, Found: map[string]bool{testAgent: true, testOtherAgent: true},
		}
	}
	launcher, err := NewTaskLauncher(TaskLauncherOptions{
		Registrations: testRegistrations(), DefaultAgent: testAgent,
		Catalog: fakeCatalog{}, Executor: executor, Observer: observer,
		ResumeLookup: &fakeResumeLookup{}, Invalidator: &fakeInvalidator{},
		ValidateRemotePath: absolutePath, Rand: bytes.NewReader(bytes.Repeat([]byte{0xab}, 32)),
	})
	require.NoError(t, err)
	return executor, observer, launcher
}

func absolutePath(_, path string) error {
	if strings.HasPrefix(path, "/") {
		return nil
	}
	return errors.New("path is not absolute")
}

func TestTaskLauncher_LaunchScriptUsesValidatedHeredocsAndDriverIdentity(t *testing.T) {
	executor := &fakeExecutor{out: []byte("::panemux-launch ok\n")}
	launcher := newTestLauncher(t, executor, nil)

	_, err := launcher.Launch(context.Background(), LaunchRequest{
		CWD: "/workspace/user/project", Prompt: "first line\nsecond line",
	})

	require.NoError(t, err)
	script := executor.lastScript()
	assert.Contains(t, script, "agent='"+testAgent+"'")
	assert.Contains(t, script, "mode='new'")
	assert.Contains(t, script, "sid='"+testSession+"'")
	assert.Contains(t, script, "name='"+testTmuxSession+"'")
	assert.Contains(t, script, "PANEMUX_CWD_abababababababababababababababab")
	assert.Contains(t, script,
		"first line\nsecond line\nPANEMUX_PROMPT_abababababababababababababababab")
	assert.Contains(t, script, testAgent+":new)\n"+`run='exec "$2" -- "$1"'`)
}

func TestTaskLauncher_ResumeTable(t *testing.T) {
	tests := []struct {
		lookupErr  error
		wantErr    error
		name       string
		agent      string
		sessionID  string
		wantCode   string
		wantReuse  string
		target     ports.ResumeTarget
		found      bool
		wantScript bool
	}{
		{name: "success with occupied session", agent: testAgent, sessionID: testSession, found: true,
			target: ports.ResumeTarget{
				CWD: "/workspace/user/project", TmuxSessionOccupied: true,
			}, wantScript: true, wantReuse: "reuse='no'"},
		{name: "success with free session", agent: testAgent, sessionID: testSession, found: true,
			target:     ports.ResumeTarget{CWD: "/workspace/user/project"},
			wantScript: true, wantReuse: "reuse='yes'"},
		{name: "unknown agent", agent: "missing", sessionID: testSession, wantErr: ErrInvalidLaunch},
		{name: "invalid session", agent: testAgent, sessionID: "not-a-session", wantErr: ErrInvalidLaunch},
		{name: "no stopped task", agent: testAgent, sessionID: testSession, wantErr: ErrNoStoppedTask},
		{name: "missing cwd", agent: testAgent, sessionID: testSession, found: true, wantErr: ErrInvalidLaunch},
		{name: "lookup failure", agent: testAgent, sessionID: testSession, lookupErr: errors.New("collect failed")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor := &fakeExecutor{out: []byte("::panemux-launch ok\n")}
			lookup := &fakeResumeLookup{target: tt.target, found: tt.found, err: tt.lookupErr}
			launcher := newTestLauncher(t, executor, lookup)

			got, err := launcher.Resume(context.Background(), "", tt.agent, tt.sessionID)

			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
			} else if tt.lookupErr != nil {
				assert.ErrorContains(t, err, "collect failed")
			} else {
				require.NoError(t, err)
			}
			if tt.wantScript {
				require.Equal(t, 1, executor.count())
				script := executor.lastScript()
				assert.Contains(t, script, "mode='resume'")
				assert.Contains(t, script, tt.wantReuse)
				assert.Contains(t, script, "sid='"+tt.sessionID+"'")
				want := Launched{
					TaskID:    "local:" + testAgent + ":" + testSession,
					SessionID: testSession, TmuxSession: testTmuxSession,
				}
				assert.Equal(t, want, got)
			} else {
				assert.Equal(t, 0, executor.count())
			}
			if tt.wantErr == nil && tt.lookupErr == nil {
				assert.Equal(t, testTmuxSession, lookup.lastTmux)
			}
		})
	}
}

func TestComposeLaunchValidationTable(t *testing.T) {
	valid := func() []ports.AgentRegistration {
		return []ports.AgentRegistration{{ID: testAgent, Launch: fakeLaunchDriver{tmux: testTmuxSession}}}
	}
	tests := []struct {
		name   string
		mutate func([]ports.AgentRegistration) []ports.AgentRegistration
		want   string
	}{
		{name: "empty id", want: "invalid agent ID", mutate: func(r []ports.AgentRegistration) []ports.AgentRegistration {
			r[0].ID = ""
			return r
		}},
		{name: "duplicate driver", want: "registered twice",
			mutate: func(r []ports.AgentRegistration) []ports.AgentRegistration { return append(r, r[0]) }},
		{name: "no run variable", mutate: func(r []ports.AgentRegistration) []ports.AgentRegistration {
			r[0].Launch = fakeLaunchDriver{command: `exec "$2"`}
			return r
		}, want: "does not set run"},
		{name: "placeholder", mutate: func(r []ports.AgentRegistration) []ports.AgentRegistration {
			r[0].Launch = fakeLaunchDriver{command: `run='x {{PROMPT}}'`}
			return r
		}, want: "holds"},
		{name: "case escape", mutate: func(r []ports.AgentRegistration) []ports.AgentRegistration {
			r[0].Launch = fakeLaunchDriver{command: "run='x' ;;\nesac"}
			return r
		}, want: "holds"},
		{name: "undeclared refusal", mutate: func(r []ports.AgentRegistration) []ports.AgentRegistration {
			r[0].Launch = fakeLaunchDriver{command: "{ say 'error too-new'; exit 0; }\nrun='x'"}
			return r
		}, want: "does not declare"},
		{name: "invalid refusal code", mutate: func(r []ports.AgentRegistration) []ports.AgentRegistration {
			r[0].Launch = fakeLaunchDriver{refusals: map[string]string{"Too New": "m"}}
			return r
		}, want: "invalid refusal code"},
		{name: "script refusal code", mutate: func(r []ports.AgentRegistration) []ports.AgentRegistration {
			r[0].Launch = fakeLaunchDriver{refusals: map[string]string{RefusedNoTmux: "m"}}
			return r
		}, want: "launch script's own"},
		{name: "empty refusal message", mutate: func(r []ports.AgentRegistration) []ports.AgentRegistration {
			r[0].Launch = fakeLaunchDriver{refusals: map[string]string{"too-new": ""}}
			return r
		}, want: "has no message"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ComposeLaunch(tt.mutate(valid()), validPath)
			assert.ErrorContains(t, err, tt.want)
		})
	}
	_, err := ComposeLaunch(valid(), validPath)
	require.NoError(t, err)
}
