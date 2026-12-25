package events

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"maps"
	"slices"
	"sort"
	"sync"
	"time"

	"panemux/internal/domain/agent"
)

// Source supplies host collections without owning publication policy.
type Source interface {
	// Hosts is the configured hosts besides the panemux host, read on every
	// cycle. The publisher reads it only with its own lock released: the
	// read enters the configuration's lock, which a config writer holds
	// while it publishes availability — reading it under the publisher lock
	// is a deadlock.
	Hosts() []string
	// CollectHostLive observes one host's running tasks within its timeout.
	// The event model excludes stopped tasks from publication.
	CollectHostLive(ctx context.Context, name string) (agent.HostResult, []agent.Task)
}

// DeferredSource stages optional observation side effects until the publisher
// accepts the result. The callback must not re-enter the publisher.
type DeferredSource interface {
	CollectHostLiveDeferred(context.Context, string) (agent.HostResult, []agent.Task, func())
}

// SnapshotSource supplies on-demand full dashboard observations on the same host loop.
type SnapshotSource interface {
	CollectHostSnapshotDeferred(context.Context, string) (agent.HostResult, []agent.Task, func())
}

// BoardSource limits lifetime observation to hosts referenced by Board panes.
// Like Hosts, the publisher reads it only with its own lock released.
type BoardSource interface{ BoardHosts() []string }

// VersionedSource marks host mutations without adding another observation loop.
type VersionedSource interface{ ObservationRevision(string) uint64 }

// HostIdentitySource marks configured-host identity replacements. Its read
// must not enter the configuration lock: it runs under the publisher's lock.
type HostIdentitySource interface{ HostIdentityRevision(string) uint64 }

// Options configures a Publisher. Every field has a default.
type Options struct {
	// Interval is how long after one observation of a host finished the
	// next begins, and how often the hosts are read.
	Interval time.Duration
	// Buffer is how many frames a subscriber may fall behind before it is
	// closed.
	Buffer int
	// TouchDelay gathers the touches of one topic into one frame.
	TouchDelay time.Duration
}

const (
	defaultEventInterval = 5 * time.Second
	defaultEventBuffer   = 256
	defaultTouchDelay    = 100 * time.Millisecond
)

// Publisher shares host observations among REST, stream, and Board consumers
// and fans live task changes out to event subscribers.
type Publisher struct {
	src Source
	// ctx ends only when the publisher closes: an observation in flight
	// when the last subscriber leaves runs to its own timeout.
	ctx    context.Context
	cancel context.CancelFunc

	// mu guards everything below it.
	model         *eventModel
	subs          map[*eventSubscriber]struct{}
	latest        map[string]agent.Snapshot
	fullRequested map[string]bool
	updated       chan struct{}
	wake          map[string]chan struct{}
	revisions     map[string]uint64
	hostIdentity  map[string]uint64
	// touched is the topics touched since the pending flush was scheduled.
	touched map[Topic]bool
	// stop is closed when observation stops.
	stop chan struct{}
	// looping is the hosts whose observation loop is running.
	looping map[string]bool
	// boardHosts is the BoardSource read of the last host synchronization,
	// cached because hostNeededLocked runs under the lock the read must
	// never be made under.
	boardHosts []string
	readers    int
	opts       Options
	mu         sync.Mutex
	runs       sync.WaitGroup
	// observing is whether observation runs.
	observing  bool
	keepAlive  bool
	supervised bool
	closed     bool
}

type eventSubscriber struct {
	frames chan Frame
	// ready is false only while Subscribe synchronizes the hosts whose state
	// its initial snapshot will already include.
	ready bool
}

// New makes a publisher. Subscribe, Collect, or Observe starts observation.
func New(src Source, opts Options) *Publisher {
	if opts.Interval <= 0 {
		opts.Interval = defaultEventInterval
	}
	if opts.TouchDelay <= 0 {
		opts.TouchDelay = defaultTouchDelay
	}
	if opts.Buffer <= 0 {
		opts.Buffer = defaultEventBuffer
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Publisher{
		src:           src,
		opts:          opts,
		ctx:           ctx,
		cancel:        cancel,
		model:         newEventModel(newEpoch()),
		subs:          map[*eventSubscriber]struct{}{},
		looping:       map[string]bool{},
		latest:        map[string]agent.Snapshot{},
		fullRequested: map[string]bool{},
		updated:       make(chan struct{}),
		wake:          map[string]chan struct{}{},
		revisions:     map[string]uint64{},
		hostIdentity:  map[string]uint64{},
	}
}

// newEpoch is 16 hex digits, chosen once per server start.
func newEpoch() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Subscribe returns the snapshot of everything currently known and the
// frames that follow it. The channel is closed by cancel, by the publisher
// closing, or when the subscriber falls Buffer frames behind. Observation
// stops after the last consumer leaves unless Board keeps it active.
func (p *Publisher) Subscribe() (Frame, <-chan Frame, func()) {
	names, board := p.readHosts()
	p.mu.Lock()
	defer p.mu.Unlock()
	sub := &eventSubscriber{frames: make(chan Frame, p.opts.Buffer)}
	if p.closed {
		close(sub.frames)
		return p.model.snapshot(), sub.frames, func() {}
	}
	if !p.observing {
		p.startLocked(names, board)
	}
	p.subs[sub] = struct{}{}
	p.syncHostsLocked(names, board)
	// The publisher lock keeps every later frame behind this snapshot, so the
	// subscriber can start listening once the synchronization it must not see
	// has finished.
	sub.ready = true
	var once sync.Once
	return p.model.snapshot(), sub.frames, func() { once.Do(func() { p.unsubscribe(sub) }) }
}

// Observe keeps host observation active for the server's Board projection,
// without allocating a stream subscriber that could fall behind.
func (p *Publisher) Observe() {
	names, board := p.readHosts()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.keepAlive = true
	if !p.observing {
		p.startLocked(names, board)
	}
}

func (p *Publisher) unsubscribe(sub *eventSubscriber) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.subs[sub]; !ok {
		return
	}
	delete(p.subs, sub)
	close(sub.frames)
	p.stopIfUnusedLocked()
}

// Close stops observation, cancels any observation in flight and closes
// every subscription.
func (p *Publisher) Close() {
	p.cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	close(p.updated)
	if p.observing {
		p.observing = false
		close(p.stop)
	}
	for sub := range p.subs {
		delete(p.subs, sub)
		close(sub.frames)
	}
}

// readHosts reads the configured and Board-referenced hosts. It always runs
// with the publisher lock released: the composed source's reads enter the
// configuration lock, and a config writer holding that lock publishes
// availability — a read made under the publisher lock deadlocks against it.
func (p *Publisher) readHosts() (names, board []string) {
	names = append([]string{""}, p.src.Hosts()...)
	if source, ok := p.src.(BoardSource); ok {
		board = source.BoardHosts()
	}
	return names, board
}

// startLocked starts observation: every host becomes pending and is
// observed at once.
func (p *Publisher) startLocked(names, board []string) {
	p.observing = true
	p.latest = map[string]agent.Snapshot{}
	p.fullRequested = map[string]bool{}
	p.stop = make(chan struct{})
	p.publishLocked(p.model.markPending())
	p.syncHostsLocked(names, board)
	if !p.supervised {
		p.supervised = true
		p.runs.Go(p.superviseHosts)
	}
}

// hostIdentityReplacementsLocked compares the configured identity revisions
// with the ones the model last synchronized. A host removed and added again
// between two membership reads has the same name but not the same identity.
func (p *Publisher) hostIdentityReplacementsLocked(names []string) []string {
	source, ok := p.src.(HostIdentitySource)
	if !ok {
		return nil
	}
	var replaced []string
	for _, name := range names {
		revision := source.HostIdentityRevision(name)
		previous, seen := p.hostIdentity[name]
		p.hostIdentity[name] = revision
		if seen && previous != revision {
			replaced = append(replaced, name)
		}
	}
	maps.DeleteFunc(p.hostIdentity, func(name string, _ uint64) bool { return !slices.Contains(names, name) })
	sort.Strings(replaced)
	return replaced
}

// syncHostsLocked publishes the hosts added and removed and starts an
// observation loop for each host that has none. The names are read by the
// caller with the lock released; see readHosts.
func (p *Publisher) syncHostsLocked(names, board []string) {
	p.boardHosts = board
	replaced := p.hostIdentityReplacementsLocked(names)
	frames := p.model.replaceHosts(replaced)
	frames = append(frames, p.model.syncHosts(names)...)
	p.publishLocked(frames)
	for name := range p.latest {
		if _, known := p.model.hosts[name]; !known {
			delete(p.latest, name)
			delete(p.fullRequested, name)
		}
	}
	close(p.updated)
	p.updated = make(chan struct{})
	if !p.observing {
		// Publishing dropped the last subscriber: nobody is left to
		// observe a host just added for.
		return
	}
	for _, name := range names {
		if !p.hostNeededLocked(name) {
			continue
		}
		if p.wake[name] == nil {
			p.wake[name] = make(chan struct{}, 1)
		}
		p.syncRevisionLocked(name)
		if !p.looping[name] {
			p.looping[name] = true
			p.runs.Go(func() { p.observeHost(name) })
		}
	}
}

// Wait joins observation workers after Close. The server calls it before
// releasing the collector and its filesystem/execution dependencies.
func (p *Publisher) Wait() { p.runs.Wait() }

// superviseHosts reads the hosts every Interval while observation runs.
func (p *Publisher) superviseHosts() {
	for {
		p.mu.Lock()
		if !p.observing {
			p.supervised = false
			p.mu.Unlock()
			return
		}
		stop := p.stop
		p.mu.Unlock()
		select {
		case <-time.After(p.opts.Interval):
		case <-stop:
		}
		names, board := p.readHosts()
		p.mu.Lock()
		if p.observing {
			p.syncHostsLocked(names, board)
		}
		p.mu.Unlock()
	}
}

// observeHost is one host's cycle: observe, publish the difference, wait
// Interval, again. It ends when observation stops or the host is removed;
// a result that arrives after either is discarded.
func (p *Publisher) observeHost(name string) {
	for {
		p.mu.Lock()
		p.syncRevisionLocked(name)
		revision, wake := p.revisions[name], p.wake[name]
		full := p.fullRequested[name]
		select {
		case <-wake:
		default:
		}
		p.mu.Unlock()
		result, observed, accept := p.collectHost(name, full)
		p.mu.Lock()
		if !p.continueLocked(name) {
			p.mu.Unlock()
			return
		}
		p.syncRevisionLocked(name)
		accepted := revision == p.revisions[name]
		if accepted {
			_, separateFull := p.src.(SnapshotSource)
			if full || !separateFull {
				p.latest[name] = agent.Snapshot{Hosts: []agent.HostResult{result}, Tasks: observed}
				delete(p.fullRequested, name)
			} else if p.readers == 0 {
				delete(p.latest, name)
			}
			close(p.updated)
			p.updated = make(chan struct{})
			p.publishLocked(p.model.applyHost(name, result, observed))
		}
		stop := p.stop
		p.mu.Unlock()

		// accept enters the configuration lock (the generation check reads
		// the connections), so it runs with the publisher lock released: a
		// config writer holding that lock publishes availability, and the
		// two waits would deadlock. Publication does not depend on the
		// outcome, so the order against publishLocked does not matter.
		if accepted && accept != nil {
			accept()
		}

		select {
		case <-time.After(p.opts.Interval):
		case <-stop:
		case <-wake:
		}
		p.mu.Lock()
		if !p.continueLocked(name) {
			p.mu.Unlock()
			return
		}
		p.mu.Unlock()
	}
}

func (p *Publisher) syncRevisionLocked(name string) {
	if source, ok := p.src.(VersionedSource); ok {
		revision := source.ObservationRevision(name)
		if p.revisions[name] != revision {
			p.revisions[name] = revision
			delete(p.latest, name)
			select {
			case p.wake[name] <- struct{}{}:
			default:
			}
		}
	}
}

func (p *Publisher) collectHost(name string, full bool) (agent.HostResult, []agent.Task, func()) {
	if src, ok := p.src.(SnapshotSource); ok && full {
		return src.CollectHostSnapshotDeferred(p.ctx, name)
	}
	if src, ok := p.src.(DeferredSource); ok {
		return src.CollectHostLiveDeferred(p.ctx, name)
	}
	result, observed := p.src.CollectHostLive(p.ctx, name)
	return result, observed, nil
}

// continueLocked reports whether name's loop goes on, and marks it ended
// when it does not.
func (p *Publisher) continueLocked(name string) bool {
	_, known := p.model.hosts[name]
	if p.observing && known && p.hostNeededLocked(name) {
		return true
	}
	delete(p.looping, name)
	delete(p.fullRequested, name)
	delete(p.wake, name)
	delete(p.revisions, name)
	delete(p.latest, name)
	p.publishLocked(p.model.applyHost(name, agent.HostResult{Status: HostPending}, nil))
	return false
}

// publishLocked hands frames to every subscriber without waiting for any:
// one whose buffer is full is closed, so it never sees a gap.
// Closing the last subscriber stops observation, as its leaving would.
func (p *Publisher) publishLocked(frames []Frame) {
	dropped := false
	for _, f := range frames {
		for sub := range p.subs {
			if !sub.ready {
				continue
			}
			select {
			case sub.frames <- f:
			default:
				delete(p.subs, sub)
				close(sub.frames)
				dropped = true
			}
		}
	}
	if dropped {
		p.stopIfUnusedLocked()
	}
}

// Touch tells every subscriber that topic changed. Touches within
// TouchDelay of the first are one frame per topic, so a burst (a relay
// reading many rows) cannot outrun a subscriber's buffer. It keeps nothing
// for later subscribers, who read the topic anyway.
func (p *Publisher) Touch(topic Topic) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.subs) == 0 || p.closed {
		return
	}
	if p.touched == nil {
		p.touched = map[Topic]bool{}
	}
	if len(p.touched) == 0 {
		time.AfterFunc(p.opts.TouchDelay, p.flushTouches)
	}
	p.touched[topic] = true
}

// PublishAvailability recomputes, records and announces one host's
// availability. It is accepted whether or not a subscriber is listening: a
// later snapshot is the latest answer either way. The recompute runs with the
// publisher lock held, so the answer is read at the same serialization point
// the model is updated at: a recompute paused anywhere cannot be applied
// after a newer one, the way a recomputed invalidation once overwrote the
// replacement probe's answer. The recompute must respect the publisher's
// lock ordering — it reads the task service and the observer, which never
// wait on the publisher while holding their own locks, and it must not reach
// the configuration lock.
func (p *Publisher) PublishAvailability(host string, recompute func() []agent.Availability) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.publishLocked(p.model.applyAvailability(host, recompute()))
}

// PublishHostTool recomputes, records and announces one host tool's view.
// Like availability, the recompute runs with the publisher lock held so a
// paused notification cannot apply an older answer after a newer one. The
// recompute reads only the host-tool service's materialized cache and its
// installer revision; it must not reach the configuration lock. A nil answer
// means the service no longer knows the tool (for example its host was
// forgotten) and publishes nothing.
func (p *Publisher) PublishHostTool(recompute func() *HostToolView) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	view := recompute()
	if view == nil {
		return
	}
	if source, ok := p.src.(HostIdentitySource); ok {
		if _, seen := p.hostIdentity[view.Host]; !seen {
			p.hostIdentity[view.Host] = source.HostIdentityRevision(view.Host)
		}
	}
	p.publishLocked(p.model.applyHostTool(*view))
}

func (p *Publisher) flushTouches() {
	p.mu.Lock()
	defer p.mu.Unlock()
	topics := make([]string, 0, len(p.touched))
	for t := range p.touched {
		topics = append(topics, string(t))
	}
	clear(p.touched)
	if len(p.subs) == 0 || p.closed {
		return
	}
	sort.Strings(topics)
	frames := make([]Frame, 0, len(topics))
	for _, t := range topics {
		frames = append(frames, p.model.next(Frame{Type: FrameTouch, Topic: Topic(t)}))
	}
	p.publishLocked(frames)
}

func (p *Publisher) stopIfUnusedLocked() {
	if !p.keepAlive && p.readers == 0 && len(p.subs) == 0 && p.observing {
		p.observing = false
		close(p.stop)
	}
}

// Collect requests full snapshots through each existing host loop. Cached full
// results are reused until a live cycle or revision invalidates them.
func (p *Publisher) Collect(ctx context.Context) agent.Snapshot {
	names, board := p.readHosts()
	p.mu.Lock()
	p.readers++
	if !p.closed && !p.observing {
		p.startLocked(names, board)
	} else if !p.closed {
		p.syncHostsLocked(names, board)
	}
	defer func() {
		p.readers--
		p.stopIfUnusedLocked()
		p.mu.Unlock()
	}()
	for {
		p.requestFullLocked()
		ready := len(p.latest) == len(p.model.hosts)
		if ready || p.closed || ctx.Err() != nil {
			snapshot := agent.Snapshot{Tasks: []agent.Task{}}
			for _, name := range p.model.sortedHostNames() {
				if latest, ok := p.latest[name]; ok {
					snapshot.Hosts = append(snapshot.Hosts, latest.Hosts...)
					snapshot.Tasks = append(snapshot.Tasks, latest.Tasks...)
				} else {
					snapshot.Hosts = append(snapshot.Hosts, agent.HostResult{
						Name: name, Status: agent.HostError, Error: "observation canceled",
					})
				}
			}
			return snapshot
		}
		updated := p.updated
		p.mu.Unlock()
		select {
		case <-updated:
		case <-ctx.Done():
		}
		p.mu.Lock()
	}
}

func (p *Publisher) hostNeededLocked(name string) bool {
	if p.readers > 0 || len(p.subs) > 0 {
		return true
	}
	if _, ok := p.src.(BoardSource); ok {
		return p.keepAlive && slices.Contains(p.boardHosts, name)
	}
	return p.keepAlive
}

func (p *Publisher) requestFullLocked() {
	if _, ok := p.src.(SnapshotSource); !ok {
		return
	}
	for name := range p.model.hosts {
		if _, ready := p.latest[name]; ready || p.fullRequested[name] {
			continue
		}
		p.fullRequested[name] = true
		select {
		case p.wake[name] <- struct{}{}:
		default:
		}
	}
}
