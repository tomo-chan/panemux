package session

import (
	"bytes"
	"context"
	"errors"
	"io"
	"time"
)

// Each new client starts with empty tmux mode caches. Only that client's first
// synchronized redraw can complete its replay; output from the old client cannot.
type tmuxAttach interface {
	newAttach(context.Context) (Session, error)
	useAttach(Session)
	closeAttach() error
}

const tmuxReplayTimeout = 5 * time.Second
const tmuxReplayLimit = 4 * 1024 * 1024

// Replay delivers a consistent snapshot before retiring the previous attach.
// A failed redraw closes only the candidate client; callers close the WebSocket
// to enter the existing reconnect policy. Input keeps using the old attach.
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
		ok := send(replayWithQueuedOutput(cached, updates))
		m.mu.Unlock()
		return ok
	}
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), tmuxReplayTimeout)
	defer cancel()
	next, err := attach.newAttach(ctx)
	if err != nil {
		return false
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
			return false
		}
		snapshot = result.data
	case <-ctx.Done():
		return false
	}
	committed = m.installAttach(attach, candidate, next, snapshot, updates, send)
	return committed
}

func (m *managedSession) installAttach(
	attach, candidate tmuxAttach, next Session, snapshot []byte,
	updates <-chan []byte, send func([]byte) bool,
) bool {
	// Keep publication stopped through replay:end, so no stale output can land
	// after the reset. The input reader never takes this lock.
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	if !send(snapshot) {
		return false
	}
	drainUpdates(updates)
	old := m.session.(tmuxAttach)
	// The original session retains its identity and metadata for API callers.
	// Subsequent retirements target the previously installed raw attach.
	if m.activeAttach != nil {
		old = m.activeAttach
	}
	attach.useAttach(next)
	m.activeAttach = candidate
	//mutation:exempt[INCREMENT_DECREMENT] equivalent: tags use equality only; either direction has the same wrap period
	m.generation++
	m.history = newReplayBuffer(sessionReplayLimitBytes)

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
	go m.pump(next, m.generation)
	_ = old.closeAttach()
	return true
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
