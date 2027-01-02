package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"

	"panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// LaunchRequest is the input of a new-task launch. Agent empty means the
// server's default agent.
type LaunchRequest struct {
	Host   string
	Agent  string
	CWD    string
	Prompt string
}

// Launched is what a successful start or resume created.
type Launched struct {
	TaskID      string `json:"task_id"`
	SessionID   string `json:"session_id"`
	TmuxSession string `json:"tmux_session"`
}

// TaskLauncher starts new agent tasks and resumes stopped ones. It composes
// the host script from the registered drivers, validates every value that
// crosses into it, runs it through the launch execution port, and reads only
// the script's fixed answer.
type TaskLauncher struct {
	catalog       ports.HostCatalog
	executor      ports.LaunchExecutor
	observer      ports.HostObserver
	resumeLookup  ports.TaskResumeLookup
	invalidator   ports.ObservationInvalidator
	probeResetter ports.ProbeResetter
	rand          io.Reader
	composer      *LaunchComposer
	resumeLocks   map[string]*resumeLock
	defaultAgent  string
	mu            sync.Mutex
}

// resumeLock serializes the resumes of one (host, session). users counts
// the holder and the waiters, so the lock is dropped once nobody needs it.
type resumeLock struct {
	held  chan struct{}
	users int
}

// TaskLauncherOptions are the ports and registrations a launcher is composed
// from.
type TaskLauncherOptions struct {
	Catalog            ports.HostCatalog
	Executor           ports.LaunchExecutor
	Observer           ports.HostObserver
	ResumeLookup       ports.TaskResumeLookup
	Invalidator        ports.ObservationInvalidator
	ProbeResetter      ports.ProbeResetter
	Rand               io.Reader
	ValidateRemotePath ports.RemotePathValidator
	DefaultAgent       string
	Registrations      []ports.AgentRegistration
}

// NewTaskLauncher validates and wires the launch use case. Composition-time
// misconfiguration is an error before any request reaches a host.
func NewTaskLauncher(opts TaskLauncherOptions) (*TaskLauncher, error) {
	composer, err := ComposeLaunch(opts.Registrations, opts.ValidateRemotePath)
	if err != nil {
		return nil, err
	}
	switch {
	case opts.Catalog == nil:
		return nil, errors.New("no host catalog")
	case opts.Executor == nil:
		return nil, errors.New("no launch executor")
	case opts.Observer == nil:
		return nil, errors.New("no host observer")
	case opts.ResumeLookup == nil:
		return nil, errors.New("no task resume lookup")
	case opts.Invalidator == nil:
		return nil, errors.New("no observation invalidator")
	case opts.ProbeResetter == nil:
		return nil, errors.New("no probe resetter")
	}
	randomness := opts.Rand
	if randomness == nil {
		randomness = rand.Reader
	}
	return &TaskLauncher{
		composer: composer, catalog: opts.Catalog, executor: opts.Executor,
		observer: opts.Observer, resumeLookup: opts.ResumeLookup, invalidator: opts.Invalidator,
		probeResetter: opts.ProbeResetter,
		rand:          randomness, defaultAgent: opts.DefaultAgent, resumeLocks: map[string]*resumeLock{},
	}, nil
}

// CanLaunch reports whether a new task of agent can be started.
func (l *TaskLauncher) CanLaunch(id string) bool { return l.composer.CanLaunch(id) }

// LaunchAgents are the agents that can be launched, in registration order.
func (l *TaskLauncher) LaunchAgents() []string { return l.composer.LaunchAgents() }

// Launch starts a new task. The driver picks the new session ID and the tmux
// session name; the launcher validates both before either reaches the script.
func (l *TaskLauncher) Launch(ctx context.Context, req LaunchRequest) (Launched, error) {
	id := req.Agent
	if id == "" {
		id = l.defaultAgent
	}
	driver, ok := l.composer.launch[id]
	if !ok {
		return Launched{}, fmt.Errorf("%w: agent %q cannot be launched", ErrInvalidLaunch, id)
	}
	if err := l.catalog.ValidateHost(req.Host); err != nil {
		return Launched{}, err //nolint:wrapcheck // preserve the host catalog error
	}
	if err := l.refuseMissingCLI(req.Host, id); err != nil {
		return Launched{}, err
	}
	sessionID, tmuxSession, err := driver.NewSession(l.rand)
	if err != nil {
		return Launched{}, err //nolint:wrapcheck // preserve the driver error
	}
	return l.execute(ctx, LaunchParams{
		Agent: id, Mode: LaunchNew, SessionID: sessionID, TmuxSession: tmuxSession,
		CWD: req.CWD, Prompt: normalizePrompt(req.Prompt),
	}, req.Host)
}

// Resume restarts the agent's own conversation of a stopped task. Resuming
// one task must not resurrect another live task in the same tmux session, so
// concurrent resumes of one agent session are serialized.
func (l *TaskLauncher) Resume(ctx context.Context, host, agentID, sessionID string) (Launched, error) {
	if agentID == "" {
		agentID = l.defaultAgent
	}
	driver, ok := l.composer.resume[agentID]
	if !ok {
		return Launched{}, fmt.Errorf("%w: agent %q cannot be resumed", ErrInvalidLaunch, agentID)
	}
	if !driver.ValidResumeSessionID(sessionID) {
		return Launched{}, fmt.Errorf("%w: session ID %q is not one %s resumes", ErrInvalidLaunch, sessionID, agentID)
	}
	if err := l.catalog.ValidateHost(host); err != nil {
		return Launched{}, err //nolint:wrapcheck // preserve the host catalog error
	}
	if err := l.refuseMissingCLI(host, agentID); err != nil {
		return Launched{}, err
	}
	// Whether the task's tmux session may be reused is decided from this
	// collection, so a second resume of the same session must not collect
	// until the first has launched: both would find the session free and
	// start the agent twice on one conversation.
	unlock, err := l.lockResume(ctx, host, agentID+"\x00"+sessionID)
	if err != nil {
		return Launched{}, err
	}
	defer unlock()

	tmuxSession := driver.TmuxSessionFor(sessionID)
	target, found, err := l.resumeLookup.FindResumeTarget(ctx, host, agentID, sessionID, tmuxSession)
	if err != nil {
		return Launched{}, err //nolint:wrapcheck // preserve the fresh-collection error
	}
	if !found {
		return Launched{}, ErrNoStoppedTask
	}
	if target.CWD == "" {
		return Launched{}, fmt.Errorf("%w: the session's working directory is not recorded", ErrInvalidLaunch)
	}
	return l.execute(ctx, LaunchParams{
		Agent: agentID, Mode: LaunchResume, SessionID: sessionID,
		TmuxSession: tmuxSession, CWD: target.CWD,
		ReuseSession: !target.TmuxSessionOccupied,
	}, host)
}

// execute validates the input, composes the script, runs it, and reads its
// answer. The answer alone decides success: stderr is ssh's transport noise,
// not a refusal.
func (l *TaskLauncher) execute(ctx context.Context, params LaunchParams, host string) (Launched, error) {
	tag, err := newHeredocTag(l.rand)
	if err != nil {
		return Launched{}, err
	}
	params.Tag = tag
	script, err := l.composer.BuildScript(params)
	if err != nil {
		return Launched{}, err
	}
	out, err := l.executor.RunLaunch(ctx, host, script)
	if err != nil {
		return Launched{}, err //nolint:wrapcheck // preserve the execution error
	}
	if err := l.composer.ParseOutput(out); err != nil {
		return Launched{}, err
	}
	launched := Launched{SessionID: params.SessionID, TmuxSession: params.TmuxSession}
	if params.SessionID != "" {
		launched.TaskID = agent.Key{Host: host, Vendor: params.Agent, SessionID: params.SessionID}.ID(0)
	}
	l.invalidator.InvalidateObservation(host)
	return launched, nil
}

// refuseMissingCLI refuses a launch when the CLI probe already answered and
// did not find the agent. The refusal drops that answer without connecting or
// probing: what is not probed is optimistic, and the next full collection
// probes the host again.
func (l *TaskLauncher) refuseMissingCLI(host, agentID string) error {
	probe := l.observer.CLIProbe(host)
	found, asked := probe.Found[agentID]
	if !probe.Current || probe.Error != "" || !asked || found {
		return nil
	}
	l.probeResetter.ResetProbe(host)
	return l.composer.errorForCode("no-" + agentID)
}

// lockResume waits, as long as ctx allows, until no other resume of the same
// session on the same host is between its collection and its launch. It only
// covers this panemux process.
func (l *TaskLauncher) lockResume(ctx context.Context, host, session string) (func(), error) {
	key := host + "\x00" + session
	lock := l.joinResumeLock(key)
	release := func() {
		l.mu.Lock()
		lock.users--
		if lock.users == 0 {
			delete(l.resumeLocks, key)
		}
		l.mu.Unlock()
	}
	select {
	case lock.held <- struct{}{}:
		return func() {
			<-lock.held
			release()
		}, nil
	case <-ctx.Done():
		release()
		return nil, fmt.Errorf("wait for another resume of the session: %w", ctx.Err())
	}
}

// joinResumeLock returns the key's lock, creating it, and counts the caller
// among its users.
func (l *TaskLauncher) joinResumeLock(key string) *resumeLock {
	l.mu.Lock()
	defer l.mu.Unlock()
	lock := l.resumeLocks[key]
	if lock == nil {
		lock = &resumeLock{held: make(chan struct{}, 1)}
		l.resumeLocks[key] = lock
	}
	lock.users++
	return lock
}

// newHeredocTag is a fresh random heredoc terminator, so a prompt line cannot
// be picked to close its own heredoc.
func newHeredocTag(randomness io.Reader) (string, error) {
	buf := make([]byte, 16)
	if _, err := io.ReadFull(randomness, buf); err != nil {
		return "", fmt.Errorf("generate heredoc tag: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
