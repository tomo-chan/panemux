package hostagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"

	"panemux/internal/agent"
	domainagent "panemux/internal/domain/agent"
)

const Protocol = 3
const RPCTimeout = 5 * time.Second
const maxMessage = 16 << 20
const (
	opHello     = "hello"
	opSubscribe = "subscribe"
	opPing      = "ping"
	opSnapshot  = "snapshot"
	opPong      = "pong"
)

type Request struct {
	Write *WriteRequest `json:"write,omitempty"`
	Op    string        `json:"op"`
	Host  string        `json:"host,omitempty"`
	ID    uint64        `json:"id,omitempty"`
	Full  bool          `json:"full,omitempty"`
}

// Message wraps the existing task structures, preserving their internal-only metadata.
type Message struct {
	ServerTime      *time.Time                            `json:"server_time,omitempty"`
	ObservedAt      *time.Time                            `json:"observed_at,omitempty"`
	UnreadableNames []string                              `json:"unreadable_names,omitempty"`
	Availability    map[agent.ID]domainagent.Availability `json:"availability,omitempty"`
	Op              string                                `json:"op"`
	Error           string                                `json:"error,omitempty"`
	Host            domainagent.HostResult                `json:"host"`
	Tasks           []domainagent.Task                    `json:"tasks,omitempty"`
	BoardAgents     []domainagent.BoardAgent              `json:"board_agents,omitempty"`
	Logs            []*domainagent.LogVersion             `json:"logs,omitempty"`
	ID              uint64                                `json:"id,omitempty"`
	Protocol        int                                   `json:"protocol"`
}

type ServerOptions struct {
	Collect     func(context.Context, bool) domainagent.Observation
	Write       func(context.Context, WriteRequest) error
	Interval    time.Duration
	IdleTimeout time.Duration
}

type observationLane struct {
	subscribers map[chan domainagent.Observation]bool
	cancel      context.CancelFunc
	latest      *domainagent.Observation
}

type Server struct {
	lanes      [2]observationLane
	idleSince  time.Time
	opts       ServerOptions
	collectors sync.WaitGroup
	clients    int
	mu         sync.Mutex
}

func NewServer(opts ServerOptions) *Server {
	if opts.Interval <= 0 {
		opts.Interval = 5 * time.Second
	}
	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = 5 * time.Minute
	}
	return &Server{opts: opts, idleSince: time.Now()}
}

func (s *Server) subscribe(ctx context.Context, full bool) (<-chan domainagent.Observation, func()) {
	index := 0
	if full {
		index = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	lane := &s.lanes[index]
	ch := make(chan domainagent.Observation, 1)
	if lane.subscribers == nil {
		lane.subscribers = map[chan domainagent.Observation]bool{}
		collectCtx, cancel := context.WithCancel(ctx)
		lane.cancel = cancel
		s.collectors.Add(1)
		go func() { defer s.collectors.Done(); s.collect(collectCtx, full, lane) }()
	}
	lane.subscribers[ch] = true
	if lane.latest != nil {
		ch <- *lane.latest
	}
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(lane.subscribers, ch)
		if len(lane.subscribers) == 0 {
			lane.cancel()
			lane.subscribers = nil
			lane.latest = nil
		}
	}
}

func (s *Server) collect(ctx context.Context, full bool, lane *observationLane) {
	for {
		callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		observation := s.opts.Collect(callCtx, full)
		cancel()
		s.mu.Lock()
		if ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		lane.latest = &observation
		for ch := range lane.subscribers {
			select {
			case <-ch:
			default:
			}
			ch <- observation
		}
		s.mu.Unlock()
		timer := time.NewTimer(s.opts.Interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer listener.Close()
	defer s.collectors.Wait()
	var runs sync.WaitGroup
	defer runs.Wait()
	go func() { <-ctx.Done(); _ = listener.Close() }()
	idle := time.NewTicker(min(s.opts.IdleTimeout, time.Second))
	defer idle.Stop()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-idle.C:
				s.mu.Lock()
				expired := s.clients == 0 && time.Since(s.idleSince) >= s.opts.IdleTimeout
				s.mu.Unlock()
				if expired {
					cancel()
					return
				}
			}
		}
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			stopped := ctx.Err() != nil
			cancel()
			if stopped {
				return nil
			}
			return fmt.Errorf("accept agent client: %w", err)
		}
		s.mu.Lock()
		s.clients++
		s.mu.Unlock()
		runs.Add(1)
		go func() {
			defer runs.Done()
			defer conn.Close()
			defer func() { s.mu.Lock(); s.clients--; s.idleSince = time.Now(); s.mu.Unlock() }()
			s.serveClient(ctx, conn, cancel)
		}()
	}
}

func writeMessage(conn net.Conn, msg Message) error {
	msg.Protocol = Protocol
	now := time.Now()
	msg.ServerTime = &now
	_ = conn.SetWriteDeadline(time.Now().Add(RPCTimeout))
	if err := json.NewEncoder(conn).Encode(msg); err != nil {
		return fmt.Errorf("write agent message: %w", err)
	}
	return nil
}

func readRequests(ctx context.Context, conn net.Conn) <-chan Request {
	requests := make(chan Request)
	go func() {
		defer close(requests)
		scanner := bufio.NewScanner(conn)
		scanner.Buffer(make([]byte, 4096), maxMessage)
		for scanner.Scan() {
			var req Request
			if json.Unmarshal(scanner.Bytes(), &req) != nil {
				return
			}
			select {
			case requests <- req:
			case <-ctx.Done():
				return
			}
		}
	}()
	return requests
}

func (s *Server) serveClient(serverCtx context.Context, conn net.Conn, stop context.CancelFunc) {
	ctx, cancel := context.WithCancel(serverCtx)
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()
	if writeMessage(conn, Message{Op: opHello}) != nil {
		return
	}
	requests := readRequests(ctx, conn)
	var updates <-chan domainagent.Observation
	unsubscribe := func() {}
	defer func() { unsubscribe() }()
	var subscription Request
	var previous []byte
	var observedAt *time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case req, ok := <-requests:
			if !ok {
				return
			}
			switch req.Op {
			case opSubscribe:
				if updates != nil || len(req.Host) > 1024 {
					return
				}
				subscription = req
				updates, unsubscribe = s.subscribe(serverCtx, req.Full)
			case opPing:
				if writeMessage(conn, Message{Op: opPong, ID: req.ID, ObservedAt: observedAt}) != nil {
					return
				}
			case opWrite:
				if writeMessage(conn, s.writeResult(serverCtx, req)) != nil {
					return
				}
			case stopCommand:
				_ = writeMessage(conn, Message{Op: "stopped", ID: req.ID})
				stop()
				return
			default:
				return
			}
		case observation := <-updates:
			var err error
			previous, err = sendObservation(conn, observation, subscription.Host, previous)
			if err != nil {
				return
			}
			observedAt = observation.CollectedAt()
		}
	}
}

func (s *Server) writeResult(ctx context.Context, req Request) Message {
	result := Message{Op: opWriteResult, ID: req.ID}
	if req.Write == nil {
		result.Error = "missing board write"
		return result
	}
	if s.opts.Write == nil {
		result.Error = "board writes are unavailable"
		return result
	}
	writeCtx, cancel := context.WithTimeout(ctx, 2*RPCTimeout)
	err := s.opts.Write(writeCtx, *req.Write)
	cancel()
	if err != nil {
		result.Error = err.Error()
	}
	return result
}

func observationMessage(observation domainagent.Observation, host string) Message {
	result, list := observation.Snapshot(host)
	msg := Message{Op: opSnapshot, Host: result, Tasks: list, BoardAgents: result.BoardAgents,
		Availability: result.CollectAvailability}
	for _, file := range result.UnreadableStateFiles {
		msg.UnreadableNames = append(msg.UnreadableNames, file.SourceName)
	}
	for _, task := range list {
		msg.Logs = append(msg.Logs, task.Log)
	}
	return msg
}

func sendObservation(conn net.Conn, observation domainagent.Observation, host string, previous []byte) ([]byte, error) {
	msg := observationMessage(observation, host)
	// Collection timestamps are freshness, not a state change.
	at := msg.Host.CollectedAt
	msg.Host.CollectedAt = nil
	state, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("encode observation: %w", err)
	}
	if bytes.Equal(previous, state) {
		return previous, nil
	}
	msg.Host.CollectedAt = at
	return state, writeMessage(conn, msg)
}
