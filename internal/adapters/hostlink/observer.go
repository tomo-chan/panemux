package hostlink

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os/exec"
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
	// answer changes — a replacement connection's first completed probe
	// included, since the host read as not probed until it answered. The
	// host is "" for the panemux host.
	ProbeChanged  func(string)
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
	// probes are each host's last probe result, and probing the hosts whose
	// probe is running; both are guarded by mu. probeRuns counts probe work.
	probes      map[string]probeEntry
	probing     map[string]bool
	probeScript string
	plans       collectPlans
	probeAgents []string
	opts        Options
	probeRuns   sync.WaitGroup
	mu          sync.Mutex
	closed      bool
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
		execution:   opts.Execution,
		plans:       plans,
		probeScript: mustComposeProbe(probeAgents),
		probeAgents: probeAgents,
		opts:        opts,
		probeCtx:    probeCtx,
		probeCancel: probeCancel,
		probes:      map[string]probeEntry{},
		probing:     map[string]bool{},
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
	out, err := o.execution.Run(ctx, host.Host(name), script)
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
// probe of its current connection is younger than probeTTL or one is
// already running. The probe runs beside the collection, which does not
// wait for it: until it answers, the previous result of the same
// connection is reported, or nothing. A failure is kept as long as a
// result, so a slow login shell is not run every collection.
func (o *Observer) StartProbe(name string) { o.beginProbe(name, false) }

// Reprobe starts probing a host whatever the age of its last probe, unless
// one is already running: a launch refused because the probe found no CLI
// asks again, so a CLI installed since is found for the next try.
func (o *Observer) Reprobe(name string) { o.beginProbe(name, true) }

func (o *Observer) beginProbe(name string, force bool) {
	conn := o.currentConn(name)
	now := o.opts.Now()
	o.mu.Lock()
	defer o.mu.Unlock()
	entry, ok := o.probes[name]
	if o.closed || o.probing[name] || name != "" && conn == nil ||
		!force && ok && entry.conn == conn && now.Sub(entry.at) < probeTTL {

		return
	}
	o.probing[name] = true
	o.probeRuns.Add(1)
	go o.probeHost(name, conn, now)
}

// probeHost runs the probe over conn and keeps what it found, unless the
// observer was closed or the host's connection replaced (or the host
// forgotten) meanwhile.
func (o *Observer) probeHost(name string, conn hostexec.Conn, at time.Time) {
	defer o.probeRuns.Done()
	ctx, cancel := context.WithTimeout(o.probeCtx, o.opts.ProbeTimeout)
	defer cancel()
	entry := probeEntry{at: at, conn: conn}
	out, err := o.runProbe(ctx, name, conn)
	if err == nil {
		entry.found, err = parseProbeOutput(out, o.probeAgents)
	}
	entry.err = err

	o.mu.Lock()
	delete(o.probing, name)
	if o.probeCtx.Err() != nil || name != "" && o.execution.Current(name) != conn {
		o.mu.Unlock()
		return
	}
	previous, known := o.probes[name]
	o.probes[name] = entry
	o.mu.Unlock()
	if o.opts.ProbeChanged != nil && (!known || previous.conn != entry.conn || !sameProbeResult(previous, entry)) {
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

// CLIProbe returns the newest probe valid for the host's current connection.
func (o *Observer) CLIProbe(name string) ports.CLIProbeResult {
	conn := o.currentConn(name)
	o.mu.Lock()
	entry, ok := o.probes[name]
	o.mu.Unlock()
	if !ok || entry.conn != conn {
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

// RetainHosts drops probe state for SSH hosts outside names.
func (o *Observer) RetainHosts(names []string) {
	keep := make(map[string]bool, len(names))
	for _, name := range names {
		keep[name] = true
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for name := range o.probes {
		if name != "" && !keep[name] {
			delete(o.probes, name)
		}
	}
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
