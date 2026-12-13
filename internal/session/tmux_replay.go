package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"time"
)

// Each new client starts with empty tmux mode caches. Only that client's first
// synchronized redraw can complete its replay; output from the old client cannot.
type tmuxAttach interface {
	newAttach(context.Context) (Session, error)
	useAttach(Session) error
	closeAttach() error
}

// tmuxReplayTimeout is a variable only so tests can shorten it.
var tmuxReplayTimeout = 5 * time.Second

// tmuxReplayRetryDelay keeps a slow link from paying the redraw deadline on
// every resume: after a failure, replays use the recorded output at once.
const tmuxReplayRetryDelay = 60 * time.Second

var tmuxReplayNow = time.Now

const tmuxReplayLimit = 4 * 1024 * 1024

// Replay delivers a consistent snapshot before retiring the previous attach.
// A failed redraw closes only the candidate client and replays the recorded
// output of the attach still in use, so a slow link keeps streaming instead of
// reconnecting into the same deadline. Input keeps using the old attach.
// For tmuxReplayRetryDelay after a failure, replays skip the new attach.
func (m *Manager) Replay(id string, updates <-chan []byte, send func([]byte) bool) bool {
	m.mu.RLock()
	entry, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return false
	}
	attach, tmux := entry.session.(tmuxAttach)
	if !tmux {
		snapshot, ok := m.Resync(id, updates)
		return ok && send(snapshot)
	}
	return entry.replayTmux(attach, updates, send)
}

func (m *managedSession) replayTmux(attach tmuxAttach, updates <-chan []byte, send func([]byte) bool) bool {
	m.replayMu.Lock()
	defer m.replayMu.Unlock()
	m.mu.Lock()
	cached, exists := m.pendingReplays[updates]
	if exists {
		delete(m.pendingReplays, updates)
		snapshot := replayWithQueuedOutput(cached, updates)
		m.mu.Unlock()
		return send(snapshot)
	}
	m.mu.Unlock()
	if tmuxReplayNow().Before(m.replayRetryAt) {
		return m.replayRecorded(updates, send)
	}
	fallback := func(reason string) bool {
		m.replayRetryAt = tmuxReplayNow().Add(tmuxReplayRetryDelay)
		//nolint:gosec // G706: the session ID is a config-defined identifier
		log.Printf("session %s tmux replay uses recorded output; new attaches resume in %v: %s",
			m.session.ID(), tmuxReplayRetryDelay, reason)
		return m.replayRecorded(updates, send)
	}

	ctx, cancel := context.WithTimeout(context.Background(), tmuxReplayTimeout)
	defer cancel()
	next, err := attach.newAttach(ctx)
	if err != nil {
		return fallback(fmt.Sprintf("new attach failed: %v", err))
	}
	candidate := next.(tmuxAttach)
	committed := false
	defer func() {
		if !committed {
			_ = candidate.closeAttach()
		}
	}()
	type result struct {
		err  error
		data []byte
	}
	ready := make(chan result, 1)
	go func() { data, err := readTmuxRedraw(next); ready <- result{err, data} }()
	var snapshot []byte
	select {
	case result := <-ready:
		if result.err != nil {
			return fallback(fmt.Sprintf("redraw ended before completing (tmux 3.2+ is required): %v", result.err))
		}
		snapshot = result.data
	case <-ctx.Done():
		return fallback(fmt.Sprintf("redraw did not complete within %v", tmuxReplayTimeout))
	}
	var sent bool
	committed, sent = m.installAttach(attach, candidate, next, snapshot, updates, send)
	return sent
}

func (m *managedSession) installAttach(
	attach, candidate tmuxAttach, next Session, snapshot []byte,
	updates <-chan []byte, send func([]byte) bool,
) (bool, bool) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return false, false
	}
	drainUpdates(updates)
	old := m.session.(tmuxAttach)
	// The original session retains its identity and metadata for API callers.
	// Subsequent retirements target the previously installed raw attach.
	if m.activeAttach != nil {
		old = m.activeAttach
	}
	if err := attach.useAttach(next); err != nil {
		m.mu.Unlock()
		return false, false
	}
	m.activeAttach = candidate
	//mutation:exempt[INCREMENT_DECREMENT] equivalent: tags use equality only; either direction has the same wrap period
	m.generation++
	m.history = m.newHistory()
	m.lastRedraw = snapshot

	if m.pendingReplays == nil {
		m.pendingReplays = make(map[<-chan []byte][]byte)
	}
	for _, subscriber := range m.subscribers {
		if subscriber == updates {
			continue
		}
		drainUpdates(subscriber)
		m.pendingReplays[subscriber] = snapshot
		subscriber <- nil
	}
	generation := m.generation
	m.mu.Unlock()
	// The old pump is stale; start the new one only after replay delivery.
	sent := send(snapshot)
	go m.pump(next, generation)
	_ = old.closeAttach()
	return true, sent
}

// replayRecorded sends the last redraw, the modes changed by output the
// history has since dropped, and the history itself.
func (m *managedSession) replayRecorded(updates <-chan []byte, send func([]byte) bool) bool {
	m.mu.Lock()
	if !m.owns(updates) {
		m.mu.Unlock()
		return false
	}
	drainUpdates(updates)
	history := m.replay()
	snapshot := append(append([]byte(nil), m.lastRedraw...), history.evictedModes()...)
	snapshot = append(snapshot, history.safeSnapshot()...)
	m.mu.Unlock()
	return send(snapshot)
}

func readTmuxRedraw(reader io.Reader) ([]byte, error) {
	var data []byte
	buf := make([]byte, 4096)
	for len(data) < tmuxReplayLimit {
		n, err := reader.Read(buf)
		data = append(data, buf[:n]...)
		for _, markers := range [][2]string{
			{"\x1b[?2026h", "\x1b[?2026l"},
			{"\x1bP=1s\x1b\\", "\x1bP=2s\x1b\\"},
		} {
			start := bytes.Index(data, []byte(markers[0]))
			if start >= 0 && bytes.Contains(data[start+len(markers[0]):], []byte(markers[1])) {
				return data, nil
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, errors.New("tmux initial redraw exceeds limit")
}

// Cached viewers may already have consumed the invalidation marker; include any
// later queued output in their replay rather than losing bytes or replaying twice.
func replayWithQueuedOutput(snapshot []byte, updates <-chan []byte) []byte {
	snapshot = append([]byte(nil), snapshot...)
	for {
		select {
		case data, open := <-updates:
			if !open {
				return snapshot
			}
			snapshot = append(snapshot, data...)
		default:
			return snapshot
		}
	}
}
