package hostlink

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
)

const defaultHostTimeout = 15 * time.Second

// Options configures an Observer. Execution and Registrations are required.
// The observer does not close Execution, which is shared with the other host
// consumers; Close only stops and waits for its own probe work.
type Options struct {
	Execution *hostexec.Pool
	Now       func() time.Time
	Logf      func(format string, args ...any)
	// ProbeChanged runs, outside the observer's locks, when a host's probe
	// answer changes. The host is "" for the panemux host.
	ProbeChanged func(string)
	// Diagnostics receives the collection script's synchronous host execution.
	Diagnostics   ports.DiagnosticsRecorder
	Registrations []ports.AgentRegistration
	HostTimeout   time.Duration
	ProbeTimeout  time.Duration
}

// Observer is the host observation adapter: it composes the fixed scripts
// from the registrations it is given, executes them through the shared host
// execution pool, reads their line protocol, and owns the asynchronous CLI
// probe cache.
type Observer struct {
	probeCtx    context.Context
	execution   *hostexec.Pool
	probeCancel context.CancelFunc
	// probes are each host's last probe result, probing the generation of
	// each host's current probe, and probeGenerations each host's generation;
	// all are guarded by mu. retained is the remote-host set most recently
	// passed to RetainHosts, once it has run. probeRuns counts probe work.
	probes           map[string]probeEntry
	probing          map[string]uint64
	probeGenerations map[string]uint64
	retained         map[string]bool
	probeScript      string
	plans            collectPlans
	probeAgents      []string
	opts             Options
	retainedKnown    bool
	closed           bool
	probeRuns        sync.WaitGroup
	mu               sync.Mutex
}

// New returns an observer. Invalid static registrations panic at startup, as
// the package-level composition did before the move.
func New(opts Options) *Observer {
	if opts.Execution == nil {
		panic("hostlink: no host execution pool")
	}
	if len(opts.Registrations) == 0 {
		panic("hostlink: no agent registrations")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logf == nil {
		opts.Logf = log.Printf
	}
	if opts.HostTimeout <= 0 {
		opts.HostTimeout = defaultHostTimeout
	}
	if opts.ProbeTimeout <= 0 {
		opts.ProbeTimeout = probeTimeout
	}
	plans := mustComposeCollect(opts.Registrations)
	probeAgents := probeAgentIDs(opts.Registrations)
	probeCtx, probeCancel := context.WithCancel(context.Background())
	return &Observer{
		execution:        opts.Execution,
		plans:            plans,
		probeScript:      mustComposeProbe(probeAgents),
		probeAgents:      probeAgents,
		opts:             opts,
		probeCtx:         probeCtx,
		probeCancel:      probeCancel,
		probes:           map[string]probeEntry{},
		probing:          map[string]uint64{},
		probeGenerations: map[string]uint64{},
	}
}

// Collect runs one collection on host within the observer's host timeout and
// reads its output. The mode selects the live script or the full script.
func (o *Observer) Collect(
	ctx context.Context, name string, mode ports.HostCollectionMode,
) (ports.HostCollection, error) {
	run := o.plans.live
	if mode == ports.HostCollectionFull {
		run = o.plans.full
	}
	ctx, cancel := context.WithTimeout(ctx, o.opts.HostTimeout)
	defer cancel()
	out, err := o.runHostScript(ctx, name, run.script, "task collection")
	if err != nil {
		return ports.HostCollection{}, err
	}
	raw, err := parseCollectOutput(out, run)
	if err != nil {
		return ports.HostCollection{}, err
	}
	return raw.collection(), nil
}

// runHostScript runs script with `sh -s` on a host through the shared
// execution pool. what names the script in errors.
func (o *Observer) runHostScript(ctx context.Context, name, script, what string) ([]byte, error) {
	started := time.Now()
	out, err := o.execution.Run(ctx, host.Host(name), script)
	if o.opts.Diagnostics != nil {
		o.opts.Diagnostics.RecordTraffic(name, ports.DiagnosticObservation, len(script)+len(out), time.Since(started))
	}
	if err != nil {
		var runErr *hostexec.RunError
		if errors.As(err, &runErr) {
			if runErr.TimedOut {
				return nil, fmt.Errorf("%s on %s did not finish within %s", what, name, o.opts.HostTimeout)
			}
			return nil, fmt.Errorf("run %s on %s: %w", what, name, err)
		}
		return nil, err //nolint:wrapcheck // preserve connection setup errors
	}
	return out, nil
}

// StartProbe starts probing a host after its full collection, unless the
// host's probe is younger than probeTTL or one in the host's current probe
// generation is already running. The probe runs beside the collection, which
// does not wait for it: until it answers, the host's previous result is
// reported, or nothing. A failure is kept as long as a result, so a slow
// login shell is not run every collection.
func (o *Observer) StartProbe(name string) { o.beginProbe(name, false) }

// Reprobe starts probing a host whatever the age of its last probe, unless
// one in the host's current probe generation is already running.
func (o *Observer) Reprobe(name string) { o.beginProbe(name, true) }

// ClearProbe drops a host's probe answer and advances its probe generation.
// A probe already running finishes without writing its answer. If that old
// probe is still running when the next collection asks, a probe of the new
// generation may start beside it; the old one can only finish and be
// discarded.
func (o *Observer) ClearProbe(name string) {
	o.mu.Lock()
	o.resetProbeLocked(name)
	o.mu.Unlock()
}

// resetProbeLocked is the one host-level probe reset: it drops the host's
// answer and advances the generation probes are checked against. The caller
// holds mu.
func (o *Observer) resetProbeLocked(name string) {
	delete(o.probes, name)
	//mutation:exempt[INCREMENT_DECREMENT] equivalent: generation equality ignores the direction of change
	o.probeGenerations[name]++
}

func (o *Observer) beginProbe(name string, force bool) {
	conn := o.currentConn(name)
	now := o.opts.Now()
	o.mu.Lock()
	generation := o.probeGenerations[name]
	entry, ok := o.probes[name]
	activeGeneration, probing := o.probing[name]
	probeRunning := probing && activeGeneration == generation
	waitingForConn := name != "" && conn == nil
	freshAnswer := !force && ok && entry.fresh(now)
	if o.closed || probeRunning || waitingForConn || freshAnswer {
		o.mu.Unlock()
		return
	}

	o.probing[name] = generation
	o.probeRuns.Add(1)
	o.mu.Unlock()
	go o.probeHost(name, conn, now, generation)
}

// probeHost runs the probe over conn and keeps what it found, unless the
// observer was closed, the host was forgotten, or the host's probe generation
// advanced meanwhile. Automatic connection replacement does not advance that
// generation: the probe answers for the configured host, not for one
// connection object, and both successful and failed answers are cached for
// the host for the TTL.
func (o *Observer) probeHost(name string, conn hostexec.Conn, at time.Time, generation uint64) {
	defer o.probeRuns.Done()
	ctx, cancel := context.WithTimeout(o.probeCtx, o.opts.ProbeTimeout)
	defer cancel()
	entry := probeEntry{at: at}
	out, err := o.runProbe(ctx, name, conn)
	if err == nil {
		entry.found, err = parseProbeOutput(out, o.probeAgents)
	}
	entry.err = err

	o.mu.Lock()
	if activeGeneration, ok := o.probing[name]; ok && activeGeneration == generation {
		delete(o.probing, name)
	}
	retained := name == "" || !o.retainedKnown || o.retained[name]
	staleGeneration := generation != o.probeGenerations[name]
	if o.probeCtx.Err() != nil || !retained || staleGeneration {
		o.mu.Unlock()
		return
	}
	previous, known := o.probes[name]
	o.probes[name] = entry
	o.mu.Unlock()
	if o.opts.ProbeChanged != nil && (!known || !sameProbeResult(previous, entry)) {
		o.opts.ProbeChanged(name)
	}

	where := hostName(name)
	switch {
	case err != nil && (!known || previous.err == nil || previous.err.Error() != err.Error()):
		o.opts.Logf("agent probe on %s: failed: %v", where, err)
	case err == nil && known && previous.err != nil:
		o.opts.Logf("agent probe on %s: answered again", where)
	}
}

// runProbe runs the probe script on a host: locally through the execution
// pool's local runner, remotely over conn, the connection its collection
// just used. It never dials, pings or drops a connection: whether a
// connection is still good is for the collection to find out, and none of
// that is in the probe's time.
func (o *Observer) runProbe(ctx context.Context, name string, conn hostexec.Conn) ([]byte, error) {
	var out []byte
	var err error
	where := ""
	if name == "" {
		out, err = o.execution.Run(ctx, host.Local, o.probeScript)
	} else {
		where = " on " + name
		out, err = conn.Run(ctx, "sh -s", strings.NewReader(o.probeScript))
	}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return out, nil
	case ctx.Err() != nil:
		return nil, fmt.Errorf("agent probe%s did not answer within %s", where, o.opts.ProbeTimeout)
	case errors.As(err, &exitErr):
		return nil, fmt.Errorf("agent probe%s exited: %s", where, exitErr)
	default:
		return nil, fmt.Errorf("agent probe%s failed: %w", where, err)
	}
}

// CLIProbe returns the host's newest probe answer.
func (o *Observer) CLIProbe(name string) ports.CLIProbeResult {
	o.mu.Lock()
	entry, ok := o.probes[name]
	o.mu.Unlock()
	if !ok {
		return ports.CLIProbeResult{}
	}
	result := ports.CLIProbeResult{Found: mapsClone(entry.found), Current: true}
	if entry.err != nil {
		result.Error = entry.err.Error()
	}
	return result
}

func mapsClone(in map[string]bool) map[string]bool {
	if in == nil {
		return nil
	}
	out := make(map[string]bool, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

// currentConn is a remote host's connection, nil for the panemux host or a
// host with none.
func (o *Observer) currentConn(name string) hostexec.Conn {
	if name == "" {
		return nil
	}
	return o.execution.Current(name)
}

// RetainHosts resets probe state for SSH hosts that fall out of names and
// keeps a probe that finishes later from bringing a forgotten host back. It
// returns the hosts whose probe state this call reset: a host already absent
// from the previous membership is not reported again on every sync.
func (o *Observer) RetainHosts(names []string) []string {
	keep := make(map[string]bool, len(names))
	for _, name := range names {
		keep[name] = true
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	previouslyRetained := o.retained
	retainedKnown := o.retainedKnown
	o.retained = keep
	o.retainedKnown = true
	dropped := map[string]bool{}
	drop := func(name string) {
		if name != "" && !keep[name] && (!retainedKnown || previouslyRetained[name]) {
			dropped[name] = true
		}
	}
	for name := range o.probes {
		drop(name)
	}
	for name := range o.probing {
		drop(name)
	}
	for name := range o.probeGenerations {
		drop(name)
	}
	reset := make([]string, 0, len(dropped))
	for name := range dropped {
		o.resetProbeLocked(name)
		reset = append(reset, name)
	}
	sort.Strings(reset)
	return reset
}

// CancelProbes stops probes in flight without waiting for them. Their
// partial results are not kept.
func (o *Observer) CancelProbes() {
	o.probeCancel()
	o.mu.Lock()
	o.closed = true
	o.mu.Unlock()
}

// WaitForProbes waits for probe work already started.
func (o *Observer) WaitForProbes() { o.probeRuns.Wait() }

// Close stops probes in flight and waits for them. The shared execution pool
// remains its owner's responsibility.
func (o *Observer) Close() {
	o.CancelProbes()
	o.WaitForProbes()
}

func hostName(name string) string {
	if name == "" {
		return "the panemux host"
	}
	return name
}
