// This file owns the task-board application service: collecting host
// observations into tasks, explicit refreshes and reconnects, answered input
// waits, and the lifecycle of summary work. Transport and command assembly
// stay behind ports.

package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"sort"
	"sync"
	"time"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// HostStatus is the domain's host collection status, kept under the task
// service's concise API name.
type HostStatus = domainagent.HostStatus

// HostResult is one host's collection outcome.
type HostResult = domainagent.HostResult

// BoardAgent is one agent detected on the host's process board.
type BoardAgent = domainagent.BoardAgent

// Snapshot is one task-board collection.
type Snapshot = domainagent.Snapshot

const (
	HostOK         = domainagent.HostOK
	HostError      = domainagent.HostError
	HostConnecting = domainagent.HostConnecting
)

// Options configures a Service. Execution, Observer, TaskLauncher and
// Registrations are required; composition owns their construction.
type Options struct {
	// SummaryStore keeps the summaries across restarts. Without one they
	// are kept in memory only.
	SummaryStore ports.TaskSummaryStore
	// Execution is the shared host execution port.
	Execution ports.HostExecution
	// Observer supplies host collection and CLI probing.
	Observer ports.HostObserver
	// TaskLauncher runs the launch and resume use cases.
	TaskLauncher LaunchUseCase
	// Diagnostics receives the elapsed time of each logical full collection.
	// It is optional; live attention collections are not reported through it.
	Diagnostics ports.DiagnosticsRecorder
	// Summarizers make a task's summary from its conversation excerpt, by
	// the task's agent. An agent missing from it uses its summary adapter's
	// own runner on the panemux host; no agent's summarizer stands in for
	// another's.
	Summarizers map[domainagent.ID]SummarizeFunc
	// Hosts returns the ssh_connections keys to collect from, read on every
	// collection so a connection added or removed in the config is picked up.
	Hosts func() []string
	// ListChanged runs, outside any lock, after background work changes what
	// the task list shows: a summary run ending.
	ListChanged func()
	// AvailabilityObserved runs after anything that can change the
	// availability REST would compute: every host collection (full or live),
	// every invalidation of a host's connection, and every host-level probe
	// reset. The publisher suppresses an unchanged answer.
	AvailabilityObserved func(string)
	Now                  func() time.Time
	// Observe supplies optional host-agent observations; errors transparently use exec.
	Observe func(context.Context, string, bool) (HostResult, []Task, error)
	// Logf writes a server log line. It defaults to log.Printf.
	Logf func(format string, args ...any)
	// AfterCollection receives a successful collection's host; consumers own background work.
	AfterCollection func(string)
	// summaryPlan replaces the summary adapters; tests use it to register an
	// agent of their own.
	summaryPlan *summaryPlanned
	// Registrations are the integrated agent registrations, in registry order.
	Registrations []ports.AgentRegistration
	// HostTimeout bounds one host's collection, including waiting for its
	// connection to come up. A connection still coming up when it expires
	// keeps dialing and serves the next collection.
	HostTimeout time.Duration
	// SummaryTimeout bounds one summarizer call.
	SummaryTimeout time.Duration
}

const defaultHostTimeout = 15 * time.Second

// errConnecting reports a host whose connection is still being set up.
var errConnecting = ports.ErrConnecting

// ErrUnknownHost is returned for a host name that is not an ssh_connections key.
var ErrUnknownHost = ports.ErrUnknownHost

// LaunchUseCase is the application use case the service delegates launching
// and resuming to.
type LaunchUseCase interface {
	Launch(context.Context, LaunchRequest) (Launched, error)
	Resume(context.Context, string, string, string) (Launched, error)
	CanLaunch(string) bool
	LaunchAgents() []string
}

// Service collects tasks through the host observation and execution ports.
type Service struct {
	execution ports.HostExecution
	// taskLauncher runs the launch and resume application use cases.
	taskLauncher LaunchUseCase
	// unreadableLogged is, per host, the unreadable state files last logged,
	// keyed by their full name; guarded by mu.
	unreadableLogged map[string]map[string]UnreadableStateFile
	// scanMetadataLogged is, per host and agent, whether withheld scan
	// metadata has already been logged; guarded by mu.
	scanMetadataLogged map[string]map[domainagent.ID]bool
	// observer runs host collection and owns the agent probe cache.
	observer ports.HostObserver
	// registrations are the agent registrations this service interprets, in
	// registry order.
	registrations []ports.AgentRegistration
	// collectAvailability is each host's collect availability from its last
	// full collection, by agent (issue #373), and collectFailed the error of
	// each host whose last full collection failed; both guarded by mu.
	collectAvailability map[string]map[domainagent.ID]Availability
	collectFailed       map[string]string
	// dismissedWaits are the wait signatures of the approval requests marked
	// "Input given" (issue #384); guarded by mu. They live in memory only:
	// after a restart a request whose turn has finished is not shown anyway.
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
	summarizers map[domainagent.ID]SummarizeFunc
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
	opts           Options
	summaryWG      sync.WaitGroup
	mu             sync.Mutex
	summaryMu      sync.Mutex
	summaryGen     uint64
	closed         bool
	summaryLoaded  bool
}

// New returns a Service. Close it to stop its background work. Composition
// retains ownership of the injected execution and observer adapters.
func New(opts Options) *Service {
	if opts.Logf == nil {
		opts.Logf = log.Printf
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.HostTimeout <= 0 {
		opts.HostTimeout = defaultHostTimeout
	}
	if opts.Execution == nil || opts.Observer == nil || opts.TaskLauncher == nil {
		panic("app: task service requires execution, observer and launch use case")
	}
	if err := validateRegistrationSet(opts.Registrations); err != nil {
		panic("app: " + err.Error())
	}
	plan, err := newSummaryPlan(opts.Registrations, summaryAdapters(opts.Registrations))
	//coverage:exempt registration validation covers inconsistent registrations before this guard
	if err != nil {
		panic("app: " + err.Error())
	}
	if opts.summaryPlan != nil {
		plan = *opts.summaryPlan
	}
	summarizers := map[domainagent.ID]SummarizeFunc{}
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
	return &Service{
		observer:             opts.Observer,
		opts:                 opts,
		execution:            opts.Execution,
		taskLauncher:         opts.TaskLauncher,
		registrations:        append([]ports.AgentRegistration(nil), opts.Registrations...),
		dismissedWaits:       map[string]bool{},
		unreadableLogged:     map[string]map[string]UnreadableStateFile{},
		scanMetadataLogged:   map[string]map[domainagent.ID]bool{},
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

// Collect collects every host concurrently. A host that fails is reported in
// its HostResult and does not hold up or hide the others.
func (s *Service) Collect(ctx context.Context) Snapshot {
	names := s.hostNames()
	s.forgetHostsExcept(names)
	s.forgetSummaryHostsExcept(names)
	collect := func(ctx context.Context, name string) (HostResult, []Task) {
		return s.measureFullCollection(name, func() (HostResult, []Task) {
			return s.collectHostAndProbe(ctx, name)
		})
	}
	return s.collectHosts(ctx, names, collect)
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
	return s.measureFullCollection(name, func() (HostResult, []Task) {
		result, list, ok := s.agentObservation(ctx, name, true)
		if !ok {
			result, list = s.collectHostAndProbe(ctx, name)
		}
		return result, list
	})
}

// measureFullCollection times one logical full collection. collectHost is
// deliberately unmeasured: its public callers wrap the whole operation here
// so an agent-observation fallback is one sample, not one sample per transport.
func (s *Service) measureFullCollection(
	name string, collect func() (HostResult, []Task),
) (HostResult, []Task) {
	started := time.Now()
	result, list := collect()
	if s.opts.Diagnostics != nil {
		s.opts.Diagnostics.RecordCollection(name, time.Since(started))
	}
	return result, list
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

// availabilityObserved reports that one host's availability inputs may have
// changed. It runs outside the service's locks: the callback recomputes
// through Availability, and the event model suppresses an unchanged answer.
func (s *Service) availabilityObserved(name string) {
	if s.opts.AvailabilityObserved != nil {
		s.opts.AvailabilityObserved(name)
	}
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
	defer s.availabilityObserved(name)
	result, raw, collectedAt, ok := s.collectRaw(ctx, name, ports.HostCollectionFull)
	if !ok {
		if result.Status == HostError {
			s.recordCollectFailure(name, result.Error)
		}
		return result, nil
	}
	tasks, unreadable, formats := deriveTasksWithDiagnostics(s.registrations, name, raw, collectedAt)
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
	defer s.availabilityObserved(name)
	result, raw, collectedAt, ok := s.collectRaw(ctx, name, ports.HostCollectionLive)
	if !ok {
		return result, nil
	}
	return result, deriveLiveTasks(s.registrations, name, raw, collectedAt)
}

// collectRaw observes one host through the observation port. ok is false
// when the host failed, which result then reports.
func (s *Service) collectRaw(
	ctx context.Context, name string, mode ports.HostCollectionMode,
) (result HostResult, raw rawSnapshot, collectedAt time.Time, ok bool) {
	result = HostResult{Name: name}
	collection, err := s.observer.Collect(ctx, name, mode)
	if err != nil {
		result.Status = HostError
		if errors.Is(err, errConnecting) {
			result.Status = HostConnecting
		} else {
			result.Error = err.Error()
		}
		return result, rawSnapshot{}, time.Time{}, false
	}

	collectedAt = s.opts.Now()
	raw = rawSnapshotFromCollection(collection)
	raw.Answered = s.answeredWaits()
	s.logScanMetadataWithheld(name, raw)
	if s.opts.AfterCollection != nil {
		s.opts.AfterCollection(name)
	}
	builder := newTaskBuilder(s.registrations, name, raw, collectedAt)
	for _, proc := range raw.Processes {
		if def, matched := ports.MatchBoard(s.registrations, proc.Command); matched {
			if pane, inTmux := builder.tmuxPane(proc.PID); inTmux && !pane.Selected {
				continue
			}
			result.BoardAgents = append(result.BoardAgents, BoardAgent{
				Agent: domainagent.ID(def.ID), PID: proc.PID, Location: builder.locationFor(proc.PID),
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

// answeredWaits is a copy of the waits marked answered, for a collection to
// decide its sessions with (internal/domain/agent's Observation.Answered).
func (s *Service) answeredWaits() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.dismissedWaits)
}

// runHostScript runs script with `sh -s` on a host: locally through
// RunLocal, remotely over the host's connection with the literal command
// `sh -s` and the script on stdin. what names the script in errors.
func (s *Service) runHostScript(ctx context.Context, name, script, what string) ([]byte, error) {
	out, err := s.execution.Run(ctx, name, script)
	if err != nil {
		var runErr *ports.HostRunError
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

// Reconnect discards a host's connection and any remembered failure, so the
// next collection dials it straight away, and clears the host's remembered
// probe answer so that collection probes it again. A dial still in flight is
// discarded too: it was made with the details the reconnect is meant to
// replace — the host was edited while it showed connecting — so its failure
// is not remembered and its connection is closed when it arrives.
func (s *Service) Reconnect(name string) error {
	if err := s.execution.Reconnect(name); err != nil {
		return err //nolint:wrapcheck // preserve shared pool errors
	}
	s.observer.ClearProbe(name)
	s.invalidateObservation(name)
	s.availabilityObserved(name)
	return nil
}

// ForgetHost invalidates pooled execution and the host's probe answer for a
// config writer, including a removed host. It deliberately avoids calling the
// Hosts membership callback.
func (s *Service) ForgetHost(name string) {
	s.execution.Forget(name)
	s.observer.ClearProbe(name)
	s.invalidateObservation(name)
	s.availabilityObserved(name)
}

// Close stops probes and summaries. Composition retains ownership of the
// injected execution adapter, which may be shared with the relay.
func (s *Service) Close() {
	s.summaryCancel()
	s.observer.CancelProbes()
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.observer.WaitForProbes()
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
	for name := range s.scanMetadataLogged {
		if name != "" && !keep[name] {
			delete(s.scanMetadataLogged, name)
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
	for _, name := range s.observer.RetainHosts(names) {
		s.availabilityObserved(name)
	}
	s.execution.Retain(names)
}

// RefreshObservations invalidates configured hosts for an explicit dashboard refresh.
func (s *Service) RefreshObservations() {
	for _, name := range append([]string{""}, s.Hosts()...) {
		s.invalidateObservation(name)
	}
}
