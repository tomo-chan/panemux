package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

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
	clears   []string
}

func (o *fakeObserver) Collect(context.Context, string, ports.HostCollectionMode) (ports.HostCollection, error) {
	return ports.HostCollection{}, errors.New("unexpected collection")
}
func (o *fakeObserver) StartProbe(string)   {}
func (o *fakeObserver) Reprobe(host string) { o.reprobes = append(o.reprobes, host) }
func (o *fakeObserver) ClearProbe(host string) {
	o.clears = append(o.clears, host)
	o.probe = ports.CLIProbeResult{}
}
func (o *fakeObserver) CLIProbe(string) ports.CLIProbeResult { return o.probe }
func (o *fakeObserver) RetainHosts([]string) []string        { return nil }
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

type fakeProbeResetter struct {
	observer *fakeObserver
	hosts    []string
}

func (r *fakeProbeResetter) ResetProbe(host string) {
	r.hosts = append(r.hosts, host)
	r.observer.ClearProbe(host)
}

func testLauncherOptions(executor *fakeExecutor, lookup *fakeResumeLookup) TaskLauncherOptions {
	if executor == nil {
		executor = &fakeExecutor{out: []byte("::panemux-launch ok\n")}
	}
	if lookup == nil {
		lookup = &fakeResumeLookup{found: true, target: ports.ResumeTarget{CWD: "/workspace/user/project"}}
	}
	observer := &fakeObserver{probe: ports.CLIProbeResult{
		Current: true, Found: map[string]bool{testAgent: true, testOtherAgent: true},
	}}
	return TaskLauncherOptions{
		Registrations:      testRegistrations(),
		DefaultAgent:       testAgent,
		Catalog:            fakeCatalog{},
		Executor:           executor,
		Observer:           observer,
		ResumeLookup:       lookup,
		Invalidator:        &fakeInvalidator{},
		ProbeResetter:      &fakeProbeResetter{observer: observer},
		ValidateRemotePath: validPath,
		Rand:               bytes.NewReader(bytes.Repeat([]byte{0xab}, 32)),
	}
}

func newTestLauncher(t *testing.T, executor *fakeExecutor, lookup *fakeResumeLookup) *TaskLauncher {
	t.Helper()
	launcher, err := NewTaskLauncher(testLauncherOptions(executor, lookup))
	require.NoError(t, err)
	return launcher
}

type launchTableCase struct {
	wantErr    error
	req        LaunchRequest
	name       string
	wantCode   string
	probe      ports.CLIProbeResult
	out        []byte
	wantScript bool
	wantClear  bool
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
			probe:     ports.CLIProbeResult{Current: true, Found: map[string]bool{testAgent: false}},
			wantCode:  "no-" + testAgent,
			wantClear: true,
		},
		{
			name: "stale probe is optimistic", req: LaunchRequest{CWD: "/w", Prompt: "go"},
			probe:      ports.CLIProbeResult{Found: map[string]bool{testAgent: false}},
			wantScript: true,
		},
		{
			name: "a probe without the agent is optimistic", req: LaunchRequest{CWD: "/w", Prompt: "go"},
			probe:      ports.CLIProbeResult{Current: true, Found: map[string]bool{testOtherAgent: false}},
			wantScript: true,
		},
		{
			name: "failed probe is optimistic", req: LaunchRequest{CWD: "/w", Prompt: "go"},
			probe: ports.CLIProbeResult{
				Current: true, Error: "probe failed", Found: map[string]bool{testAgent: false},
			},
			wantScript: true,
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
			assert.Equal(t, tt.wantClear, len(observer.clears) == 1)
			assert.Empty(t, observer.reprobes, "a cached cli_missing refusal only clears the answer")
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
		ProbeResetter:      &fakeProbeResetter{observer: observer},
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
		host       string
		agent      string
		sessionID  string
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
		{name: "unknown host", host: "missing", agent: testAgent, sessionID: testSession, wantErr: errUnknownTestHost},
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

			got, err := launcher.Resume(context.Background(), tt.host, tt.agent, tt.sessionID)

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

func TestComposeLaunchChecksEveryRefusal(t *testing.T) {
	registrations := []ports.AgentRegistration{{ID: testAgent, Launch: fakeLaunchDriver{
		command:  "{ say 'error too-new'; exit 0; }\n{ say 'error unexpected'; exit 0; }\nrun='x'",
		refusals: map[string]string{"too-new": "m"},
	}}}

	_, err := ComposeLaunch(registrations, validPath)

	assert.ErrorContains(t, err, "does not declare")
}

func TestNewTaskLauncherValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*TaskLauncherOptions)
		want   string
	}{
		{name: "no path validator", want: "no remote path validator", mutate: func(o *TaskLauncherOptions) {
			o.ValidateRemotePath = nil
		}},
		{name: "no catalog", want: "no host catalog", mutate: func(o *TaskLauncherOptions) { o.Catalog = nil }},
		{name: "no executor", want: "no launch executor", mutate: func(o *TaskLauncherOptions) { o.Executor = nil }},
		{name: "no observer", want: "no host observer", mutate: func(o *TaskLauncherOptions) { o.Observer = nil }},
		{name: "no resume lookup", want: "no task resume lookup", mutate: func(o *TaskLauncherOptions) {
			o.ResumeLookup = nil
		}},
		{name: "no invalidator", want: "no observation invalidator", mutate: func(o *TaskLauncherOptions) {
			o.Invalidator = nil
		}},
		{name: "no probe resetter", want: "no probe resetter", mutate: func(o *TaskLauncherOptions) {
			o.ProbeResetter = nil
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := testLauncherOptions(nil, nil)
			tt.mutate(&opts)
			_, err := NewTaskLauncher(opts)
			assert.ErrorContains(t, err, tt.want)
		})
	}
}

func TestTaskLauncherCapabilities(t *testing.T) {
	launcher := newTestLauncher(t, nil, nil)

	assert.True(t, launcher.CanLaunch(testAgent))
	assert.True(t, launcher.CanLaunch(testOtherAgent))
	assert.False(t, launcher.CanLaunch("missing"))
	assert.Equal(t, []string{testAgent, testOtherAgent}, launcher.LaunchAgents())
}

type launchScriptValidationCase struct {
	name   string
	mutate func(*LaunchParams)
	want   string
}

func launchScriptValidationCases() []launchScriptValidationCase {
	return []launchScriptValidationCase{
		{name: "unknown launch agent", want: `agent "missing" cannot be launched`, mutate: func(p *LaunchParams) {
			p.Agent = "missing"
		}},
		{name: "bad new session", want: "is not one a new", mutate: func(p *LaunchParams) {
			p.SessionID = "bad"
		}},
		{name: "unknown resume agent", want: `agent "missing" cannot be resumed`, mutate: func(p *LaunchParams) {
			p.Agent, p.Mode, p.SessionID = "missing", LaunchResume, testSession
		}},
		{name: "bad resume session", want: "is not one " + testAgent + " resumes", mutate: func(p *LaunchParams) {
			p.Mode, p.SessionID = LaunchResume, "bad"
		}},
		{name: "bad tmux name", want: "tmux session name", mutate: func(p *LaunchParams) {
			p.TmuxSession = "bad'name"
		}},
		{name: "bad tag", want: "heredoc tag", mutate: func(p *LaunchParams) { p.Tag = "bad" }},
		{name: "bad cwd", want: "path is empty", mutate: func(p *LaunchParams) { p.CWD = "" }},
		{name: "empty prompt", want: "prompt is empty", mutate: func(p *LaunchParams) { p.Prompt = " " }},
		{name: "long prompt", want: "longer than", mutate: func(p *LaunchParams) {
			p.Prompt = strings.Repeat("a", MaxPromptBytes+1)
		}},
		{name: "NUL prompt", want: "NUL", mutate: func(p *LaunchParams) { p.Prompt = "a\x00b" }},
		{name: "own terminator", want: "its own terminator", mutate: func(p *LaunchParams) {
			p.Prompt = "ok\nPANEMUX_PROMPT_" + testHeredocTag
		}},
	}
}

func TestLaunchComposerBuildScriptValidationTable(t *testing.T) {
	composer, err := ComposeLaunch(testRegistrations(), validPath)
	require.NoError(t, err)
	base := func() LaunchParams {
		return LaunchParams{
			Agent: testAgent, Mode: LaunchNew, SessionID: testSession, TmuxSession: testTmuxSession,
			CWD: "/workspace/user/project", Prompt: "go", Tag: testHeredocTag,
		}
	}
	for _, tt := range launchScriptValidationCases() {
		t.Run(tt.name, func(t *testing.T) {
			params := base()
			tt.mutate(&params)
			_, err := composer.BuildScript(params)
			assert.ErrorIs(t, err, ErrInvalidLaunch)
			assert.ErrorContains(t, err, tt.want)
		})
	}
}

func TestLaunchComposerBuildScriptSuccessDetails(t *testing.T) {
	composer, err := ComposeLaunch(testRegistrations(), validPath)
	require.NoError(t, err)
	params := LaunchParams{
		Agent: testAgent, Mode: LaunchResume, SessionID: testSession, TmuxSession: testTmuxSession,
		CWD: "/workspace/user/project", Tag: testHeredocTag, ReuseSession: true, HandoverTenths: 3,
	}

	script, err := composer.BuildScript(params)

	require.NoError(t, err)
	assert.Contains(t, script, "mode='resume'")
	assert.Contains(t, script, "reuse='yes'")
	assert.Contains(t, script, "[ \"$i\" -ge 3 ]")
}

func TestLaunchComposerParseOutput(t *testing.T) {
	composer, err := ComposeLaunch(testRegistrations(), validPath)
	require.NoError(t, err)

	require.NoError(t, composer.ParseOutput([]byte("banner\n::panemux-launch ok\n")))
	err = composer.ParseOutput([]byte("::panemux-launch error no-tmux\n"))
	assert.EqualError(t, err, "tmux is not installed on the host")
	err = composer.ParseOutput([]byte("::panemux-launch error unddeclared\n"))
	assert.EqualError(t, err, `the host refused the launch ("unddeclared")`)
	err = composer.ParseOutput([]byte("banner without an answer\n"))
	assert.EqualError(t, err, "the host did not answer the launch")
}

func TestTaskLauncherInvalidatesOnlyAfterASuccessfulAnswer(t *testing.T) {
	tests := []struct {
		execErr   error
		name      string
		out       []byte
		wantHost  bool
		wantError bool
	}{
		{name: "success", out: []byte("::panemux-launch ok\n"), wantHost: true},
		{name: "execution failure", execErr: errors.New("dial failed"), wantError: true},
		{name: "host refusal", out: []byte("::panemux-launch error no-tmux\n"), wantError: true},
		{name: "no answer", out: []byte("noise\n"), wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor := &fakeExecutor{out: tt.out, err: tt.execErr}
			opts := testLauncherOptions(executor, nil)
			invalidator := &fakeInvalidator{}
			opts.Invalidator = invalidator
			launcher, err := NewTaskLauncher(opts)
			require.NoError(t, err)

			_, err = launcher.Launch(context.Background(), LaunchRequest{
				Host: "build-box", CWD: "/workspace/user/project", Prompt: "go",
			})

			assert.Equal(t, tt.wantError, err != nil)
			if tt.wantHost {
				assert.Equal(t, []string{"build-box"}, invalidator.hosts)
			} else {
				assert.Empty(t, invalidator.hosts)
			}
		})
	}
}

func TestTaskLauncher_DriverSessionErrorRunsNothing(t *testing.T) {
	newSessionErr := errors.New("no randomness")
	registrations := testRegistrations()
	registrations[0].Launch = fakeLaunchDriver{
		sessionID: testSession, tmux: testTmuxSession, newErr: newSessionErr,
	}
	executor := &fakeExecutor{out: []byte("::panemux-launch ok\n")}
	opts := testLauncherOptions(executor, nil)
	opts.Registrations = registrations
	launcher, err := NewTaskLauncher(opts)
	require.NoError(t, err)

	_, err = launcher.Launch(context.Background(), LaunchRequest{CWD: "/w", Prompt: "go"})

	assert.ErrorIs(t, err, newSessionErr)
	assert.Equal(t, 0, executor.count())
}

func TestTaskLauncher_ResumeEmptyAgentUsesTheComposedDefault(t *testing.T) {
	executor := &fakeExecutor{out: []byte("::panemux-launch ok\n")}
	launcher := newTestLauncher(t, executor, nil)

	_, err := launcher.Resume(context.Background(), "", "", testSession)

	require.NoError(t, err)
	assert.Equal(t, 1, executor.count())
	assert.Contains(t, executor.lastScript(), "resume")
}

func TestTaskLauncher_ResumeRefusesAMissingCLIBeforeLookup(t *testing.T) {
	lookup := &fakeResumeLookup{found: true, target: ports.ResumeTarget{CWD: "/w"}}
	observer := &fakeObserver{probe: ports.CLIProbeResult{
		Current: true, Found: map[string]bool{testAgent: false},
	}}
	executor := &fakeExecutor{out: []byte("::panemux-launch ok\n")}
	opts := testLauncherOptions(executor, lookup)
	opts.Observer = observer
	opts.ProbeResetter = &fakeProbeResetter{observer: observer}
	launcher, err := NewTaskLauncher(opts)
	require.NoError(t, err)

	_, err = launcher.Resume(context.Background(), "", testAgent, testSession)

	var launchErr *LaunchError
	require.ErrorAs(t, err, &launchErr)
	assert.Equal(t, "no-"+testAgent, launchErr.Code)
	assert.Equal(t, 0, lookup.calls)
	assert.Equal(t, 0, executor.count())
	assert.Equal(t, []string{""}, observer.clears)
	assert.Empty(t, observer.reprobes)
}

// The refusal consumes the stale missing answer: with no answer afterwards,
// the host is not_probed and the next launch is optimistic.
func TestTaskLauncher_LaunchAfterAMissingCLIRefusalIsOptimistic(t *testing.T) {
	executor := &fakeExecutor{out: []byte("::panemux-launch ok\n")}
	observer := &fakeObserver{probe: ports.CLIProbeResult{
		Current: true, Found: map[string]bool{testAgent: false},
	}}
	opts := testLauncherOptions(executor, nil)
	opts.Observer = observer
	opts.ProbeResetter = &fakeProbeResetter{observer: observer}
	launcher, err := NewTaskLauncher(opts)
	require.NoError(t, err)
	req := LaunchRequest{CWD: "/w", Prompt: "go"}

	_, err = launcher.Launch(context.Background(), req)
	var launchErr *LaunchError
	require.ErrorAs(t, err, &launchErr)
	assert.Equal(t, "no-"+testAgent, launchErr.Code)

	_, err = launcher.Launch(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, 1, executor.count())
}

type blockingLaunchExecutor struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (e *blockingLaunchExecutor) RunLaunch(context.Context, string, string) ([]byte, error) {
	e.once.Do(func() { close(e.started) })
	<-e.release
	return []byte("::panemux-launch ok\n"), nil
}

func TestTaskLauncher_ResumeWaitingCanBeCanceled(t *testing.T) {
	executor := &blockingLaunchExecutor{started: make(chan struct{}), release: make(chan struct{})}
	lookup := &fakeResumeLookup{found: true, target: ports.ResumeTarget{CWD: "/w"}}
	opts := testLauncherOptions(nil, lookup)
	opts.Executor = executor
	launcher, err := NewTaskLauncher(opts)
	require.NoError(t, err)
	firstDone := make(chan error, 1)
	go func() {
		_, resumeErr := launcher.Resume(context.Background(), "", testAgent, testSession)
		firstDone <- resumeErr
	}()
	select {
	case <-executor.started:
	case <-time.After(time.Second):
		t.Fatal("the first resume did not reach execution")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = launcher.Resume(ctx, "", testAgent, testSession)

	require.ErrorContains(t, err, "wait for another resume of the session")
	assert.Equal(t, 1, lookup.calls, "the second resume never read task state")
	assert.Len(t, launcher.resumeLocks, 1, "the first resume still holds the serialized session")
	close(executor.release)
	select {
	case err := <-firstDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("the first resume did not finish")
	}
	assert.Empty(t, launcher.resumeLocks, "the finished and canceled resumes both released the lock")
}

func TestNewHeredocTag(t *testing.T) {
	tag, err := newHeredocTag(bytes.NewReader(bytes.Repeat([]byte{0xab}, 16)))
	require.NoError(t, err)
	assert.Equal(t, "abababababababababababababababab", tag)

	_, err = newHeredocTag(bytes.NewReader(nil))
	assert.ErrorContains(t, err, "generate heredoc tag")
}

func TestNormalizePrompt(t *testing.T) {
	assert.Equal(t, "one\ntwo", normalizePrompt(" \r\none\r\ntwo\r\n"))
}

func TestComposeLaunchSkipsARegistrationWithoutLaunchOrResume(t *testing.T) {
	registrations := append(testRegistrations(), ports.AgentRegistration{ID: "neither"})

	composer, err := ComposeLaunch(registrations, validPath)

	require.NoError(t, err)
	assert.NotContains(t, composer.script, "neither:")
	_, known := composer.messages["no-neither"]
	assert.False(t, known)
}

func TestComposeLaunchValidatesResumeFragments(t *testing.T) {
	registrations := testRegistrations()
	registrations[0].Resume = fakeResumeDriver{command: `exec "$2" -- "$3"`}

	_, err := ComposeLaunch(registrations, validPath)

	assert.ErrorContains(t, err, "does not set resume")
}

func TestLaunchComposer_PromptSizeAndHandoverBoundaries(t *testing.T) {
	composer, err := ComposeLaunch(testRegistrations(), validPath)
	require.NoError(t, err)
	base := LaunchParams{
		Agent: testAgent, Mode: LaunchNew, SessionID: testSession, TmuxSession: testTmuxSession,
		CWD: "/workspace/user/project", Tag: testHeredocTag,
	}
	assert.Equal(t, 32768, MaxPromptBytes)
	base.Prompt = strings.Repeat("a", 32768)
	script, err := composer.BuildScript(base)
	require.NoError(t, err, "exactly the byte limit is accepted")
	assert.Contains(t, script, "[ \"$i\" -ge 50 ]")

	base.HandoverTenths = -1
	script, err = composer.BuildScript(base)
	require.NoError(t, err)
	assert.Contains(t, script, "[ \"$i\" -ge 50 ]", "nonpositive values use the production wait")
}

func TestTaskLauncher_LaunchWithoutASessionIDHasNoTaskIDYet(t *testing.T) {
	registrations := testRegistrations()
	registrations[0].Launch = fakeLaunchDriver{sessionID: "", tmux: testTmuxSession}
	executor := &fakeExecutor{out: []byte("::panemux-launch ok\n")}
	opts := testLauncherOptions(executor, nil)
	opts.Registrations = registrations
	launcher, err := NewTaskLauncher(opts)
	require.NoError(t, err)

	got, err := launcher.Launch(context.Background(), LaunchRequest{CWD: "/w", Prompt: "go"})

	require.NoError(t, err)
	assert.Equal(t, Launched{TmuxSession: testTmuxSession}, got)
}

func TestTaskLauncher_LaunchAgentsReturnsACopy(t *testing.T) {
	launcher := newTestLauncher(t, nil, nil)

	ids := launcher.LaunchAgents()
	ids[0] = "changed"

	assert.Equal(t, testAgent, launcher.LaunchAgents()[0])
}

func TestTaskLauncher_DefaultRandomness(t *testing.T) {
	executor := &fakeExecutor{out: []byte("::panemux-launch ok\n")}
	opts := testLauncherOptions(executor, nil)
	opts.Rand = nil
	launcher, err := NewTaskLauncher(opts)
	require.NoError(t, err)

	_, err = launcher.Launch(context.Background(), LaunchRequest{CWD: "/w", Prompt: "go"})

	require.NoError(t, err)
	assert.Equal(t, 1, executor.count())
}

func TestComposeLaunchRefusalCodeOwnership(t *testing.T) {
	for _, code := range []string{RefusedUnsupported, "no-" + testAgent} {
		t.Run(code, func(t *testing.T) {
			registrations := testRegistrations()
			registrations[0].Launch = fakeLaunchDriver{refusals: map[string]string{code: "mine"}}
			_, err := ComposeLaunch(registrations, validPath)
			assert.ErrorContains(t, err, "launch script's own")
		})
	}
}

func TestComposeLaunchAllowsAFragmentToPrintItsOwnNoAgentCode(t *testing.T) {
	registrations := testRegistrations()
	registrations[0].Launch = fakeLaunchDriver{
		command: "say 'error no-" + testAgent + "'\nrun='exec \"$2\" -- \"$1\"'",
	}

	_, err := ComposeLaunch(registrations, validPath)

	require.NoError(t, err)
}

func TestComposeLaunchAcceptsAResumeOnlyRegistration(t *testing.T) {
	registrations := []ports.AgentRegistration{{ID: testAgent, Resume: fakeResumeDriver{}}}

	composer, err := ComposeLaunch(registrations, validPath)

	require.NoError(t, err)
	assert.False(t, composer.CanLaunch(testAgent))
	assert.Contains(t, composer.script, testAgent+":resume)")
}

func TestPendingHostName(t *testing.T) {
	assert.Equal(t, "the panemux host", pendingHostName(""))
	assert.Equal(t, "build-box", pendingHostName("build-box"))
}
