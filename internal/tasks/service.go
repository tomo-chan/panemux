// Package tasks collects the agent sessions running on each host panemux
// knows — the panemux host itself and every ssh_connections entry — for the
// task dashboard (issue #252).
//
// Collection does not depend on panes. It keeps one SSH connection per host,
// reused across collections and independent of any pane's own connection,
// and runs one fixed script over it (collectScript) that reads only what the
// agents write for themselves (~/.claude/sessions, ~/.claude/projects) and
// what `ps` and `tmux` report. The shared observer owns periodic collection;
// direct collections also validate explicit task mutations.
package tasks

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"sort"
	"sync"
	"time"

	"panemux/internal/agent"
	"panemux/internal/homedir"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/session"
)

// Conn is the command adapter used by the shared execution pool.
type Conn = hostexec.Conn

// HostStatus is whether a host's tasks could be collected.
type HostStatus string

// Host statuses. Connecting means the first connection is still being set
// up and has not failed; the host's tasks appear on a later collection.
const (
	HostOK         HostStatus = "ok"
	HostError      HostStatus = "error"
	HostConnecting HostStatus = "connecting"
)

// HostResult is one host's outcome in a collection.
type HostResult struct {
	CollectAvailability map[agent.ID]Availability `json:"-"`
	BoardAgents         []BoardAgent              `json:"-"`
	CollectedAt         *time.Time                `json:"collected_at,omitempty"`
	// Name is the ssh_connections key, or "" for the panemux host.
	Name   string     `json:"name"`
	Status HostStatus `json:"status"`
	Error  string     `json:"error,omitempty"`
	// UnreadableStateFiles are the host's Claude Code state files that could
	// not be read (issue #313). Only a full collection reports them.
	UnreadableStateFiles []UnreadableStateFile `json:"unreadable_state_files,omitempty"`
}

// BoardAgent is an agent detected from the collection's own process table.
// PID chooses the newest matching descendant without another pane exec.
type BoardAgent struct {
	Agent    agent.ID
	Location Location
	PID      int
}

// Snapshot is one collection across every host.
type Snapshot struct {
	Hosts []HostResult `json:"hosts"`
	Tasks []Task       `json:"tasks"`
}

// Options configures a Service. Only Hosts and Dial are required.
type Options struct {
	// Observe supplies optional host-agent observations; errors transparently use exec.
	Observe func(context.Context, string, bool) (HostResult, []Task, error)
	// Execution supplies the shared pool; nil constructs one from the legacy adapter options.
	Execution *hostexec.Pool
	// Hosts returns the ssh_connections keys to collect from, read on every
	// collection so a connection added or removed in the config is picked up.
	Hosts func() []string
	// Dial opens a connection to the named host.
	Dial func(name string) (Conn, error)
	// RunLocal runs the collection script on the panemux host.
	RunLocal func(ctx context.Context, script string) ([]byte, error)
	Now      func() time.Time
	// Rand is the random source for the session IDs and heredoc tags a task
	// launch generates. It defaults to crypto/rand.
	Rand io.Reader
	// Summarizers make a task's summary from its conversation excerpt, by
	// the task's agent. An agent missing from it uses its summary adapter's
	// own runner on the panemux host (`claude -p`, `codex exec`); no agent's
	// summarizer stands in for another's.
	Summarizers map[agent.ID]SummarizeFunc
	// Logf writes a server log line. It defaults to log.Printf.
	Logf func(format string, args ...any)
	// SummaryStore keeps the summaries across restarts. Without one they
	// are kept in memory only.
	SummaryStore *SummaryStore
	// SummariesChanged runs after each summary run ends, outside any lock.
	SummariesChanged func()
	// AfterCollection receives a successful collection; consumers own background work.
	AfterCollection func(host.Host)
	// summaryPlan replaces the summary adapters checked against the
	// registry; tests use it to register an agent of their own.
	summaryPlan *summaryPlanned
	// HostTimeout bounds one host's collection, including waiting for its
	// connection to come up. A connection still coming up when it expires
	// keeps dialing and serves the next collection.
	HostTimeout time.Duration
	// RetryAfter is how long a host whose connection failed is left alone
	// before an ordinary collection dials it again. Reconnect skips the wait.
	RetryAfter time.Duration
	// SummaryTimeout bounds one summarizer call.
	SummaryTimeout time.Duration
}

const (
	defaultHostTimeout = 15 * time.Second
	defaultRetryAfter  = time.Minute
	// pingTimeout is the shared execution pool keepalive bound.
	pingTimeout = 5 * time.Second
)

// errConnecting reports a host whose connection is still being set up.
var errConnecting = hostexec.ErrConnecting

// ErrUnknownHost is returned for a host name that is not an ssh_connections key.
var ErrUnknownHost = hostexec.ErrUnknownHost

// Service collects tasks through the shared host execution pool.
type Service struct {
	execution *hostexec.Pool
	// localGate, when set, lets the local live collection reuse lastLive,
	// its last output, taken at lastLiveAt, while nothing it reads changed.
	localGate *changeGate
	lastLive  []byte
	// resumeLocks makes each (host, session) resume's collection and launch
	// one step; see Service.Resume.
	resumeLocks map[string]*resumeLock
	// unreadableLogged is, per host, the unreadable state files last logged,
	// keyed by their full name; guarded by mu.
	unreadableLogged map[string]map[string]UnreadableStateFile
	// probes are each host's last agent probe, collectAvailability each
	// host's collect availability from its last full collection, by agent
	// (issue #373), and collectFailed the error of each host whose last full
	// collection failed; all guarded by mu.
	probes              map[string]probeEntry
	collectAvailability map[string]map[agent.ID]Availability
	collectFailed       map[string]string
	// probing are the hosts whose probe is running, guarded by mu. The
	// probes run beside the collections, under probeCtx, which ends when
	// the service is closed; probeRuns counts them, and probeTimeout
	// bounds each.
	probing     map[string]bool
	probeCtx    context.Context
	probeCancel context.CancelFunc
	// dismissedWaits are the wait signatures of the codex approval requests
	// marked "Input given" (issue #384); guarded by mu. They live in memory
	// only: after a restart a request whose turn has finished is not shown
	// anyway.
	dismissedWaits       map[string]bool
	observationRevisions map[string]uint64
	// The task summaries; see summaries.go. summaryMu guards summaries and
	// summaryTasks. summaryCtx ends when the service is closed; summaryWG
	// counts summary work.
	summaries    map[summaryKey]*summaryEntry
	summaryTasks map[string]map[summaryKey]summaryTask
	// summaryPlan is the summary adapters, and summarizers each agent's
	// summarizer.
	summaryPlan summaryPlanned
	summarizers map[agent.ID]SummarizeFunc
	// summaryHosts are the hosts configured at the last collection, nil
	// before it. summaryLoaded is whether opts.SummaryStore was read,
	// summaryLoadErr the last error reading it, and summaryGen the
	// generation of the last set of summaries handed to it.
	summaryHosts map[string]bool
	// warnedModels are the unexpected models already logged; summaryMu
	// guards it.
	warnedModels   map[string]bool
	summaryLoadErr string
	summarySlots   chan struct{}
	summaryCtx     context.Context
	summaryCancel  context.CancelFunc
	lastLiveAt     time.Time
	opts           Options
	summaryWG      sync.WaitGroup
	probeRuns      sync.WaitGroup
	probeTimeout   time.Duration
	mu             sync.Mutex
	summaryMu      sync.Mutex
	gateMu         sync.Mutex
	summaryGen     uint64
	closed         bool
	ownsExecution  bool
	summaryLoaded  bool
}

// localGateFor fills in RunLocal and returns the gate of this machine's own
// live collection; a RunLocal a caller supplies is a stand-in the gate cannot
// see into, so it gets none.
func localGateFor(opts *Options) *changeGate {
	if opts.RunLocal != nil {
		return nil
	}
	opts.RunLocal = runLocal
	home, err := homedir.Dir()
	if err != nil {
		return nil
	}
	return newLocalGate(home, func() time.Time { return opts.Now() })
}

// New returns a Service. Close it to release its connections.
func New(opts Options) *Service {
	if opts.Logf == nil {
		opts.Logf = log.Printf
	}
	gate := localGateFor(&opts)
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.HostTimeout <= 0 {
		opts.HostTimeout = defaultHostTimeout
	}
	if opts.RetryAfter <= 0 {
		opts.RetryAfter = defaultRetryAfter
	}
	if opts.Rand == nil {
		opts.Rand = rand.Reader
	}
	plan := summaryPlan
	if opts.summaryPlan != nil {
		plan = *opts.summaryPlan
	}
	summarizers := map[agent.ID]SummarizeFunc{}
	for id, r := range plan.adapters {
		summarizers[id] = r.runner.newSummarizer()
		if f := opts.Summarizers[id]; f != nil {
			summarizers[id] = f
		}
	}
	if opts.SummaryTimeout <= 0 {
		opts.SummaryTimeout = defaultSummaryTimeout
	}
	summaryCtx, summaryCancel := context.WithCancel(context.Background())
	probeCtx, probeCancel := context.WithCancel(context.Background())
	ownsExecution := opts.Execution == nil
	if ownsExecution {
		opts.Execution = hostexec.New(hostexec.Options{
			Hosts: opts.Hosts, Dial: opts.Dial, RunLocal: opts.RunLocal, Now: opts.Now, RetryAfter: opts.RetryAfter,
		})
	}
	return &Service{
		localGate:            gate,
		probing:              map[string]bool{},
		probeCtx:             probeCtx,
		probeCancel:          probeCancel,
		probeTimeout:         probeTimeout,
		opts:                 opts,
		execution:            opts.Execution,
		ownsExecution:        ownsExecution,
		resumeLocks:          map[string]*resumeLock{},
		dismissedWaits:       map[string]bool{},
		observationRevisions: map[string]uint64{},
		summaries:            map[summaryKey]*summaryEntry{},
		summaryTasks:         map[string]map[summaryKey]summaryTask{},
		summaryPlan:          plan,
		summarizers:          summarizers,
		summarySlots:         make(chan struct{}, summaryConcurrency),
		summaryCtx:           summaryCtx,
		summaryCancel:        summaryCancel,
	}
}

// runLocal runs the collection script with `sh -s`. The command is a
// literal and the script, itself a constant, arrives on stdin. HOME is set
// from internal/homedir so the script reads the same home directory the rest
// of panemux resolves.
//
// The script runs in a process group of its own, and the whole group is
// killed when ctx ends: a probe the script started (lsof, a subshell) holds
// its stdout open, and killing sh alone would leave Output waiting for that
// probe. WaitDelay bounds the wait for anything that escaped the group.
func runLocal(ctx context.Context, script string) ([]byte, error) {
	return hostexec.RunLocal(ctx, script) //nolint:wrapcheck // preserve the task adapter error contract
}

// Collect collects every host concurrently. A host that fails is reported in
// its HostResult and does not hold up or hide the others.
func (s *Service) Collect(ctx context.Context) Snapshot {
	names := s.hostNames()
	s.forgetHostsExcept(names)
	s.forgetSummaryHostsExcept(names)
	return s.collectHosts(ctx, names, s.collectHostAndProbe)
}

// CollectAttention is Collect for the input-wait notifications (issue
// #278): every host, concurrently and each on its own, but running
// attentionScript and listing the running tasks only. It reads nothing the
// summaries use and leaves what they know alone.
func (s *Service) CollectAttention(ctx context.Context) Snapshot {
	names := s.hostNames()
	s.forgetHostsExcept(names)
	return s.collectHosts(ctx, names, s.collectHostAttention)
}

// Hosts is the ssh_connections hosts collected from, besides the panemux
// host, sorted. A connection to a host no longer listed is closed, as a
// collection across every host would.
func (s *Service) Hosts() []string {
	names := s.hostNames()
	s.forgetHostsExcept(names)
	s.forgetSummaryHostsExcept(names)
	return names
}

// CollectHostLive is the lightweight running-task view for one host.
// The shared publisher requests CollectHostSnapshot only for REST reads.
func (s *Service) CollectHostLive(ctx context.Context, name string) (HostResult, []Task) {
	if result, list, ok := s.agentObservation(ctx, name, false); ok {
		return result, list
	}
	return s.collectHostAttention(ctx, name)
}

// CollectHostSnapshot supplies both full dashboard records and live observations.
func (s *Service) CollectHostSnapshot(ctx context.Context, name string) (HostResult, []Task) {
	if result, list, ok := s.agentObservation(ctx, name, true); ok {
		return result, list
	}
	return s.collectHostAndProbe(ctx, name)
}

// ObservationRevision identifies the host version read by the shared observer.
func (s *Service) ObservationRevision(name string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	version := s.observationRevisions[name]
	s.observationRevisions[name] = version
	return version
}

func (s *Service) invalidateObservation(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observationRevisions[name]++
}

// collectHosts runs collect for the panemux host and each of names at once.
func (s *Service) collectHosts(ctx context.Context, names []string,
	collect func(ctx context.Context, name string) (HostResult, []Task),
) Snapshot {
	results := make([]HostResult, len(names)+1)
	taskLists := make([][]Task, len(names)+1)
	var wg sync.WaitGroup
	run := func(i int, name string) {
		defer wg.Done()
		results[i], taskLists[i] = collect(ctx, name)
	}
	wg.Add(len(names) + 1)
	go run(0, "")
	for i, name := range names {
		go run(i+1, name)
	}
	wg.Wait()

	snapshot := Snapshot{Hosts: results, Tasks: []Task{}}
	for _, list := range taskLists {
		snapshot.Tasks = append(snapshot.Tasks, list...)
	}
	return snapshot
}

func (s *Service) hostNames() []string {
	var names []string
	if s.opts.Hosts != nil {
		for _, name := range s.opts.Hosts() {
			if name != "" {
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	return names
}

func (s *Service) collectHost(ctx context.Context, name string) (HostResult, []Task) {
	result, raw, collectedAt, ok := s.collectRaw(ctx, name, collectPlan.full)
	if !ok {
		if result.Status == HostError {
			s.recordCollectFailure(name, result.Error)
		}
		return result, nil
	}
	tasks, unreadable, formats := buildTasksWithDiagnostics(name, raw, collectedAt)
	result.UnreadableStateFiles = unreadable
	s.logUnreadableStateFiles(name, unreadable)
	s.recordCollectAvailability(name, formats)
	s.rememberSummaryTasks(name, tasks)
	return result, tasks
}

// collectHostAndProbe is collectHost for the full collection the dashboard
// runs, which also starts probing a collected host's agent CLIs, without
// waiting for it; a resume's or a lookup's collection does not probe.
func (s *Service) collectHostAndProbe(ctx context.Context, name string) (HostResult, []Task) {
	result, tasks := s.collectHost(ctx, name)
	if result.Status == HostOK {
		s.startProbe(name)
	}
	return result, tasks
}

// logUnreadableStateFiles logs a host's unreadable state files when one
// appears or its reason changes, and when one can be read again or is gone —
// not on every collection, which runs every few seconds while the dashboard
// is shown.
func (s *Service) logUnreadableStateFiles(host string, files []UnreadableStateFile) {
	// Keyed by the full name: two names that differ only after the bound
	// share their bounded File.
	current := make(map[string]UnreadableStateFile, len(files))
	for _, f := range files {
		current[f.SourceName] = f
	}
	s.mu.Lock()
	if s.unreadableLogged == nil {
		s.unreadableLogged = map[string]map[string]UnreadableStateFile{}
	}
	previous := s.unreadableLogged[host]
	s.unreadableLogged[host] = current
	s.mu.Unlock()

	where := hostName(host)
	for _, f := range files {
		if previous[f.SourceName].Reason != f.Reason {
			s.opts.Logf("task collection on %s: state file %q cannot be read: %s: %q", where, f.File, f.Reason, f.Detail)
		}
	}
	var gone []string
	for name := range previous {
		if _, ok := current[name]; !ok {
			gone = append(gone, name)
		}
	}
	sort.Strings(gone)
	for _, name := range gone {
		s.opts.Logf("task collection on %s: state file %q can be read again or is gone", where, previous[name].File)
	}
}

func (s *Service) collectHostAttention(ctx context.Context, name string) (HostResult, []Task) {
	result, raw, collectedAt, ok := s.collectRaw(ctx, name, collectPlan.live)
	if !ok {
		return result, nil
	}
	return result, buildLiveTasks(name, raw, collectedAt)
}

// collectRaw runs run's script on one host within HostTimeout and parses what it
// printed. ok is false when the host failed, which result then reports.
// runCollection runs run's script on host name and says when. The local
// live collection reuses its last output, and the time it was taken, while
// the change gate sees nothing it reads change (issue #595).
func (s *Service) runCollection(ctx context.Context, name string, run collectRun) ([]byte, time.Time, error) {
	gated := name == "" && s.localGate != nil && run.script == collectPlan.live.script
	if gated {
		s.gateMu.Lock()
		defer s.gateMu.Unlock()
		if !s.localGate.changed() && s.lastLive != nil {
			return s.lastLive, s.lastLiveAt, nil
		}
		s.lastLive = nil
	}
	out, err := s.runHostScript(ctx, name, run.script, "task collection")
	if err != nil {
		return nil, time.Time{}, err
	}
	at := s.opts.Now()
	if gated {
		s.lastLive, s.lastLiveAt = out, at
	}
	return out, at, nil
}

func (s *Service) collectRaw(
	ctx context.Context, name string, run collectRun,
) (result HostResult, raw rawSnapshot, collectedAt time.Time, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, s.opts.HostTimeout)
	defer cancel()

	result = HostResult{Name: name}
	out, collectedAt, err := s.runCollection(ctx, name, run)
	if err != nil {
		result.Status = HostError
		if errors.Is(err, errConnecting) {
			result.Status = HostConnecting
		} else {
			result.Error = err.Error()
		}
		return result, rawSnapshot{}, time.Time{}, false
	}

	raw, err = parseCollectOutput(out, run)
	if err != nil {
		result.Status = HostError
		result.Error = err.Error()
		return result, rawSnapshot{}, time.Time{}, false
	}
	s.dropDismissedPermissions(name, &raw)
	if s.opts.AfterCollection != nil {
		s.opts.AfterCollection(host.Host(name))
	}
	builder := newTaskBuilder(name, raw, collectedAt)
	for _, proc := range raw.Processes {
		if def, matched := agent.MatchBoardProcess(proc.Command); matched {
			if pane, inTmux := builder.tmuxPane(proc.PID); inTmux && !pane.Selected {
				continue
			}
			result.BoardAgents = append(result.BoardAgents, BoardAgent{
				Agent: def.ID, PID: proc.PID, Location: builder.locate(proc.PID),
			})
		}
	}
	result.Status = HostOK
	result.CollectedAt = &collectedAt
	return result, raw, collectedAt, true
}

// ErrInvalidWait is returned by DismissWait for a request with no wait
// signature.
var ErrInvalidWait = errors.New("no wait signature")

// DismissWait marks the codex approval request whose wait signature this is
// as answered ("Input given", issue #384): the session is no longer shown
// waiting on it. A newer request of the session signs differently and waits
// again. A signature that names no such request changes nothing.
func (s *Service) DismissWait(signature string, hosts ...string) error {
	if signature == "" {
		return ErrInvalidWait
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dismissedWaits[signature] = true
	if len(hosts) > 0 {
		s.observationRevisions[hosts[0]]++
	} else {
		for name := range s.observationRevisions {
			s.observationRevisions[name]++
		}
	}
	return nil
}

// dropDismissedPermissions removes from a host's collection the approval
// requests marked answered.
func (s *Service) dropDismissedPermissions(host string, raw *rawSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A parsed collection carries a part for each collect adapter; codex's
	// is missing only when codex is not collected, and then there is no
	// request to drop.
	codex, ok := raw.Agents[agent.Codex].(*codexCollected)
	if !ok {
		return
	}
	for sessionID, record := range codex.Permissions {
		if s.dismissedWaits[codexPermissionSignature(host, sessionID, record.At)] {
			delete(codex.Permissions, sessionID)
		}
	}
}

// runHostScript runs script with `sh -s` on a host: locally through
// RunLocal, remotely over the host's connection with the literal command
// `sh -s` and the script on stdin. what names the script in errors.
func (s *Service) runHostScript(ctx context.Context, name, script, what string) ([]byte, error) {
	out, err := s.execution.Run(ctx, host.Host(name), script)
	if err != nil {
		var runErr *hostexec.RunError
		if errors.As(err, &runErr) {
			if runErr.TimedOut {
				return nil, fmt.Errorf("%s on %s did not finish within %s", what, name, s.opts.HostTimeout)
			}
			return nil, fmt.Errorf("run %s on %s: %w", what, name, err)
		}
		return nil, err //nolint:wrapcheck // preserve connection setup errors
	}
	return out, nil
}

// InspectGitContext resolves Git metadata for cwd on a remote host over the
// host's collection connection. It never dials: a host with no connection
// open reports an error, and the next collection sets one up.
func (s *Service) InspectGitContext(ctx context.Context, host, cwd string) (session.GitContext, error) {
	conn := s.openConn(host)
	if conn == nil {
		return session.GitContext{}, fmt.Errorf("no connection to %s", host)
	}
	gitCtx, err := conn.InspectGitContext(ctx, cwd)
	if err != nil {
		return session.GitContext{}, fmt.Errorf("inspect git context on %s: %w", host, err)
	}
	return gitCtx, nil
}

// openConn is the host's open connection, or nil. It never dials.
func (s *Service) openConn(name string) Conn { return s.execution.Current(name) }

// Reconnect discards a host's connection and any remembered failure, so the
// next collection dials it straight away. A dial still in flight is
// discarded too: it was made with the details the reconnect is meant to
// replace — the host was edited while it showed connecting — so its failure
// is not remembered and its connection is closed when it arrives.
func (s *Service) Reconnect(name string) error {
	if err := s.execution.Reconnect(name); err != nil {
		return err //nolint:wrapcheck // preserve shared pool errors
	}
	s.invalidateObservation(name)
	return nil
}

// ForgetHost invalidates pooled execution for a config writer, including a
// removed host. It deliberately avoids calling the Hosts membership callback.
func (s *Service) ForgetHost(name string) {
	s.execution.Forget(name)
	s.invalidateObservation(name)
}

// Close stops probes and summaries, and closes only an execution pool it created.
// The caller retains ownership of an injected pool shared with Agent Board.
func (s *Service) Close() {
	s.summaryCancel()
	s.probeCancel()
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	if s.ownsExecution {
		s.execution.Close()
	}
	s.probeRuns.Wait()
}

// forgetHostsExcept closes connections to hosts no longer configured.
func (s *Service) forgetHostsExcept(names []string) {
	keep := make(map[string]bool, len(names))
	for _, name := range names {
		keep[name] = true
	}
	s.mu.Lock()
	for name := range s.unreadableLogged {
		if name != "" && !keep[name] {
			delete(s.unreadableLogged, name)
		}
	}
	for name := range s.probes {
		if name != "" && !keep[name] {
			delete(s.probes, name)
		}
	}
	for name := range s.collectAvailability {
		if name != "" && !keep[name] {
			delete(s.collectAvailability, name)
		}
	}
	for name := range s.collectFailed {
		if name != "" && !keep[name] {
			delete(s.collectFailed, name)
		}
	}
	s.mu.Unlock()
	s.execution.Retain(names)
}

// RefreshObservations invalidates configured hosts for an explicit dashboard refresh.
func (s *Service) RefreshObservations() {
	for _, name := range append([]string{""}, s.Hosts()...) {
		s.invalidateObservation(name)
	}
}
