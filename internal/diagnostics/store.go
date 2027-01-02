// Package diagnostics implements the in-memory diagnostics store.
package diagnostics

import (
	"slices"
	"strings"
	"sync"
	"time"

	"panemux/internal/ports"
)

const stalledAfter = 100 * time.Millisecond

type hostCounters struct {
	traffic     map[ports.DiagnosticTrafficKind]ports.DiagnosticTraffic
	collection  ports.DiagnosticLatencySeries
	propagation ports.DiagnosticLatencySeries
}

// Store is the process-lifetime, memory-only diagnostics implementation.
type Store struct {
	startedAt time.Time
	hosts     map[string]*hostCounters
	conflicts ports.DiagnosticTaskConflicts
	mu        sync.Mutex
}

// NewStore returns a store whose lifetime starts at startedAt.
func NewStore(startedAt time.Time) *Store {
	return &Store{startedAt: startedAt, hosts: map[string]*hostCounters{}}
}

// responseHostName keeps the panemux host's empty storage identity distinct
// from a configured SSH connection whose key is literally "local". The SSH
// form uses the same ssh: prefix as task IDs; connection keys cannot contain
// a colon, so the representation cannot collide with another configured key.
func responseHostName(name string) string {
	if name == "" {
		return "local"
	}
	if name == "local" {
		return "ssh:local"
	}
	return name
}

func validKind(kind ports.DiagnosticTrafficKind) bool {
	switch kind {
	case ports.DiagnosticTerminalInput, ports.DiagnosticTerminalOutput,
		ports.DiagnosticObservation, ports.DiagnosticMessage, ports.DiagnosticPreview:
		return true
	default:
		return false
	}
}

func (s *Store) hostLocked(name string) *hostCounters {
	entry := s.hosts[name]
	if entry == nil {
		entry = &hostCounters{traffic: map[ports.DiagnosticTrafficKind]ports.DiagnosticTraffic{}}
		s.hosts[name] = entry
	}
	return entry
}

func addLatency(series *ports.DiagnosticLatencySeries, elapsed time.Duration) {
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at zero the clamp assigns the value already held
	if elapsed < 0 {
		elapsed = 0
	}
	ms := uint64(elapsed / time.Millisecond)
	series.Count++
	series.SumMS += ms
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at equality the maximum already holds the same value
	if ms > series.MaxMS {
		series.MaxMS = ms
	}
	series.LastMS = ms
}

// RecordTraffic records one synchronous transport operation. Writes counts
// operations, including ones that later report an error; bytes is the byte
// total the seam can account for.
func (s *Store) RecordTraffic(
	host string, kind ports.DiagnosticTrafficKind, bytes int, blocked time.Duration,
) {
	if !validKind(kind) {
		return
	}
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at zero the clamp assigns the value already held
	if bytes < 0 {
		bytes = 0
	}
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at zero the clamp assigns the value already held
	if blocked < 0 {
		blocked = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.hostLocked(host)
	traffic := entry.traffic[kind]
	traffic.Bytes += uint64(bytes)
	traffic.Writes++
	addLatency(&traffic.Blocked, blocked)
	if blocked > stalledAfter {
		traffic.StalledMSTotal += uint64(blocked / time.Millisecond)
	}
	entry.traffic[kind] = traffic
}

// RecordCollection records one complete host collection.
func (s *Store) RecordCollection(host string, elapsed time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	addLatency(&s.hostLocked(host).collection, elapsed)
}

// RecordPropagation records publication of one frame derived from a collection.
func (s *Store) RecordPropagation(host string, elapsed time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	addLatency(&s.hostLocked(host).propagation, elapsed)
}

// RecordTaskConflict records one state-check 409. cliMissing additionally
// increments the separate missing-CLI counter.
func (s *Store) RecordTaskConflict(action ports.DiagnosticTaskAction, cliMissing bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch action {
	case ports.DiagnosticActionLaunch:
		s.conflicts.Launch++
	case ports.DiagnosticActionResume:
		s.conflicts.Resume++
	case ports.DiagnosticActionAttach:
		s.conflicts.Attach++
	default:
		return
	}
	if cliMissing {
		s.conflicts.CLIMissing++
	}
}

// Snapshot returns a sorted copy of the counters. Relay backlog is not stored
// here because the router owns it; the API composes it when answering.
func (s *Store) Snapshot() ports.DiagnosticsSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.hosts))
	for name := range s.hosts {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		return strings.Compare(responseHostName(a), responseHostName(b))
	})
	result := ports.DiagnosticsSnapshot{
		StartedAt:     s.startedAt,
		Hosts:         make([]ports.DiagnosticHost, 0, len(names)),
		TaskConflicts: s.conflicts,
		Relay:         ports.DiagnosticRelay{Destinations: []ports.DiagnosticRelayDestination{}},
	}
	for _, name := range names {
		entry := s.hosts[name]
		host := ports.DiagnosticHost{
			Name:        responseHostName(name),
			Traffic:     make(map[ports.DiagnosticTrafficKind]ports.DiagnosticTraffic, len(entry.traffic)),
			Collection:  entry.collection,
			Propagation: entry.propagation,
		}
		for kind, traffic := range entry.traffic {
			host.Traffic[kind] = traffic
		}
		result.Hosts = append(result.Hosts, host)
	}
	return result
}
