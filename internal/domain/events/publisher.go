package events

import (
	"context"
	"crypto/rand"
	"encoding/hex"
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

// SnapshotSource supplies on-demand full dashboard observations on the same host loop.
type SnapshotSource interface {
	CollectHostSnapshot(context.Context, string) (agent.HostResult, []agent.Task)
}

// VersionedSource marks host mutations without adding another observation loop.
type VersionedSource interface{ ObservationRevision(string) uint64 }

// Options configures a Publisher. Every field has a default.
type Options struct {
	// RecordCollection and RecordPropagation are optional diagnostics callbacks.
	// They receive elapsed times only; host is the configured host name.
	RecordCollection  func(host string, elapsed time.Duration)
	RecordPropagation func(host string, elapsed time.Duration)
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

// Publisher shares host observations among REST and stream consumers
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
	// touched is the topics touched since the pending flush was scheduled.
	touched map[Topic]bool
	// stop is closed when observation stops.
	stop chan struct{}
	// looping is the hosts whose observation loop is running.
	looping map[string]bool
	opts    Options
	readers int
	mu      sync.Mutex
	runs    sync.WaitGroup
	// observing is whether observation runs.
	observing  bool
	supervised bool
	closed     bool
}

type eventSubscriber struct {
	frames chan Frame
	// ready is false only while Subscribe synchronizes the hosts whose state
	// its initial snapshot will already include.
	ready bool
}

// New makes a publisher. Subscribe or Collect starts observation.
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
// stops after the last consumer leaves.
func (p *Publisher) Subscribe() (Frame, <-chan Frame, func()) {
	names := p.readHosts()
	p.mu.Lock()
	defer p.mu.Unlock()
	sub := &eventSubscriber{frames: make(chan Frame, p.opts.Buffer)}
	if p.closed {
		close(sub.frames)
		return p.model.snapshot(), sub.frames, func() {}
	}
	if !p.observing {
		p.startLocked(names)
	}
	p.subs[sub] = struct{}{}
	p.syncHostsLocked(names)
	// The publisher lock keeps every later frame behind this snapshot, so the
	// subscriber can start listening once the synchronization it must not see
	// has finished.
	sub.ready = true
	var once sync.Once
	return p.model.snapshot(), sub.frames, func() { once.Do(func() { p.unsubscribe(sub) }) }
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

// readHosts reads the configured hosts. It always runs
// with the publisher lock released: the composed source's reads enter the
// configuration lock, and a config writer holding that lock publishes
// availability — a read made under the publisher lock deadlocks against it.
func (p *Publisher) readHosts() []string {
	return append([]string{""}, p.src.Hosts()...)
}

// startLocked starts observation: every host becomes pending and is
// observed at once.
func (p *Publisher) startLocked(names []string) {
	p.observing = true
	p.latest = map[string]agent.Snapshot{}
	p.fullRequested = map[string]bool{}
	p.stop = make(chan struct{})
	p.publishLocked(p.model.markPending())
	p.syncHostsLocked(names)
	if !p.supervised {
		p.supervised = true
		p.runs.Go(p.superviseHosts)
	}
}

// syncHostsLocked publishes the hosts added and removed and starts an
// observation loop for each host that has none. The names are read by the
// caller with the lock released; see readHosts.
func (p *Publisher) syncHostsLocked(names []string) {
	p.publishLocked(p.model.syncHosts(names))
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
		names := p.readHosts()
		p.mu.Lock()
		if p.observing {
			p.syncHostsLocked(names)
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
		collectionStarted := time.Now()
		result, observed := p.collectHost(name, full)
		collectionFinished := time.Now()
		if p.opts.RecordCollection != nil {
			p.opts.RecordCollection(name, collectionFinished.Sub(collectionStarted))
		}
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
			frames := p.model.applyHost(name, result, observed)
			p.publishObservedFramesLocked(name, frames, collectionFinished)
		}
		stop := p.stop
		p.mu.Unlock()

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

// publishObservedFramesLocked publishes one accepted collection's frames and
// records each frame's server-side propagation time. The publisher lock is
// already held, as publishLocked requires.
func (p *Publisher) publishObservedFramesLocked(
	name string, frames []Frame, collectionFinished time.Time,
) {
	for _, frame := range frames {
		p.publishLocked([]Frame{frame})
		if p.opts.RecordPropagation != nil {
			p.opts.RecordPropagation(name, time.Since(collectionFinished))
		}
	}
}

func (p *Publisher) collectHost(name string, full bool) (agent.HostResult, []agent.Task) {
	if src, ok := p.src.(SnapshotSource); ok && full {
		return src.CollectHostSnapshot(p.ctx, name)
	}
	return p.src.CollectHostLive(p.ctx, name)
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
	if p.readers == 0 && len(p.subs) == 0 && p.observing {
		p.observing = false
		close(p.stop)
	}
}

// Collect requests full snapshots through each existing host loop. Cached full
// results are reused until a live cycle or revision invalidates them.
func (p *Publisher) Collect(ctx context.Context) agent.Snapshot {
	names := p.readHosts()
	p.mu.Lock()
	p.readers++
	if !p.closed && !p.observing {
		p.startLocked(names)
	} else if !p.closed {
		p.syncHostsLocked(names)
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

func (p *Publisher) hostNeededLocked(string) bool {
	return p.readers > 0 || len(p.subs) > 0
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
