package hostagent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"

	"panemux/internal/host"
	"panemux/internal/tasks"
)

type stream struct {
	conn     net.Conn
	err      error
	changed  chan struct{}
	latest   *Message
	pong     uint64
	sequence uint64
	mu       sync.Mutex
}

func scanMessage(scanner *bufio.Scanner) (Message, error) {
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return Message{}, fmt.Errorf("read agent: %w", err)
		}
		return Message{}, errors.New("agent disconnected")
	}
	var msg Message
	if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
		return Message{}, fmt.Errorf("decode agent: %w", err)
	}
	if msg.Protocol != Protocol {
		return Message{}, ErrProtocol
	}
	return msg, nil
}

func newStream(ctx context.Context, conn net.Conn, name string, full bool) (*stream, error) {
	abort := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer abort()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), maxMessage)
	hello, err := scanMessage(scanner)
	if err == nil && hello.Op != opHello {
		err = errors.New("invalid agent greeting")
	}
	if err == nil {
		err = json.NewEncoder(conn).Encode(Request{Op: opSubscribe, Host: name, Full: full})
	}
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("subscribe agent: %w", err)
	}
	result := &stream{conn: conn, changed: make(chan struct{})}
	go result.read(scanner)
	return result, nil
}

func (s *stream) read(scanner *bufio.Scanner) {
	defer s.conn.Close()
	for {
		msg, err := scanMessage(scanner)
		s.mu.Lock()
		if err != nil {
			s.err = err
		} else {
			switch msg.Op {
			case opSnapshot:
				adjustObservationClock(&msg, time.Now())
				s.latest = &msg
			case opPong:
				s.pong = msg.ID
			default:
				s.err = errors.New("unexpected agent message")
			}
		}
		close(s.changed)
		s.changed = make(chan struct{})
		failed := s.err != nil
		s.mu.Unlock()
		if failed {
			return
		}
	}
}

// observe is serialized by its client lane. A ping reply is required even when
// a cached snapshot exists; unrelated SSH traffic never satisfies this RPC.
func (s *stream) observe(ctx context.Context) (Message, error) {
	abort := context.AfterFunc(ctx, func() { _ = s.conn.Close() })
	defer abort()
	s.sequence++
	if err := json.NewEncoder(s.conn).Encode(Request{Op: opPing, ID: s.sequence}); err != nil {
		if ctx.Err() != nil {
			return Message{}, fmt.Errorf("agent ping: %w", ctx.Err())
		}
		return Message{}, fmt.Errorf("agent ping: %w", err)
	}
	for {
		s.mu.Lock()
		msg, err, changed := s.latest, s.err, s.changed
		ready := msg != nil && s.pong == s.sequence
		s.mu.Unlock()
		if ctx.Err() != nil {
			return Message{}, fmt.Errorf("agent RPC: %w", ctx.Err())
		}
		if err != nil {
			return Message{}, err
		}
		if ready {
			snapshot := *msg
			snapshot.Tasks = slices.Clone(msg.Tasks)
			snapshot.Host.UnreadableStateFiles = slices.Clone(msg.Host.UnreadableStateFiles)
			return snapshot, nil
		}
		select {
		case <-ctx.Done():
			return Message{}, fmt.Errorf("agent RPC: %w", ctx.Err())
		case <-changed:
		}
	}
}

func (s *stream) close() { _ = s.conn.Close() }

type clientKey struct {
	host host.Host
	full bool
}
type clientLane struct {
	retryAt time.Time
	usedAt  time.Time
	err     error
	stream  *stream
	mu      sync.Mutex
}

type Client struct {
	tool   *Tool
	dial   func(context.Context, host.Host, string) (net.Conn, error)
	lanes  map[clientKey]*clientLane
	cancel context.CancelFunc
	done   chan struct{}
	mu     sync.Mutex
	closed bool
}

func NewClient(tool *Tool, dial func(context.Context, host.Host, string) (net.Conn, error)) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	client := &Client{tool: tool, dial: dial, lanes: map[clientKey]*clientLane{},
		cancel: cancel, done: make(chan struct{})}
	tool.Changed = client.Forget
	go client.expire(ctx)
	return client
}

func (c *Client) lane(key clientKey) (*clientLane, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errors.New("agent client is closed")
	}
	lane := c.lanes[key]
	if lane == nil {
		lane = &clientLane{}
		c.lanes[key] = lane
	}
	return lane, nil
}

func (c *Client) Observe(ctx context.Context, name string, full bool) (tasks.HostResult, []tasks.Task, error) {
	lane, err := c.lane(clientKey{host.Host(name), full})
	if err != nil {
		return tasks.HostResult{}, nil, err
	}
	lane.mu.Lock()
	defer lane.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, RPCTimeout)
	defer cancel()
	if lane.stream == nil && time.Now().Before(lane.retryAt) {
		return tasks.HostResult{}, nil, lane.err
	}
	msg, err := c.observe(ctx, lane, host.Host(name), full)
	if err != nil {
		if lane.stream != nil {
			lane.stream.close()
			lane.stream = nil
		}
		lane.err = err
		lane.retryAt = time.Now().Add(time.Minute)
		c.tool.observationFallback(host.Host(name), full, err)
		return tasks.HostResult{}, nil, err
	}
	lane.usedAt = time.Now()
	if msg.Host.Status != tasks.HostOK {
		err = fmt.Errorf("agent collection failed: %s", msg.Host.Error)
		c.tool.observationFallback(host.Host(name), full, err)
		return tasks.HostResult{}, nil, err
	}
	c.tool.observationFallback(host.Host(name), full, nil)
	for i, name := range msg.UnreadableNames {
		if i < len(msg.Host.UnreadableStateFiles) {
			msg.Host.UnreadableStateFiles[i].SourceName = name
		}
	}
	msg.Host.BoardAgents = msg.BoardAgents
	msg.Host.CollectAvailability = msg.Availability
	for i := range msg.Tasks {
		if i < len(msg.Logs) {
			msg.Tasks[i].Log = msg.Logs[i]
		}
	}
	return msg.Host, msg.Tasks, nil
}

func adjustObservationClock(msg *Message, now time.Time) {
	if msg.Host.CollectedAt == nil {
		return
	}
	offset := now.Sub(*msg.Host.CollectedAt)
	for i := range msg.Tasks {
		for _, field := range []**time.Time{&msg.Tasks[i].StatusSince, &msg.Tasks[i].StartedAt} {
			if *field != nil {
				at := (**field).Add(offset)
				*field = &at
			}
		}
	}
	msg.Host.CollectedAt = &now
}

func (c *Client) observe(ctx context.Context, lane *clientLane, h host.Host, full bool) (Message, error) {
	if lane.stream == nil {
		path, err := c.tool.start(ctx, h)
		if err != nil {
			return Message{}, err
		}
		var conn net.Conn
		if h == host.Local {
			conn, err = dialLocal(ctx, path)
		} else if c.dial != nil {
			conn, err = c.dial(ctx, h, path)
		} else {
			err = errors.New("SSH streamlocal unavailable")
		}
		if err != nil {
			return Message{}, fmt.Errorf("agent streamlocal: %w", err)
		}
		lane.stream, err = newStream(ctx, conn, string(h), full)
		if err != nil {
			return Message{}, err
		}
	}
	return lane.stream.observe(ctx)
}

func (c *Client) Forget(h host.Host) {
	for _, lane := range c.detach(h) {
		closeLane(lane)
	}
}

// Invalidate detaches before the configuration writer releases its membership
// lock. Closing an admitted call waits outside that lock, avoiding a dial cycle.
func (c *Client) Invalidate(h host.Host) {
	lanes := c.detach(h)
	go func() {
		for _, lane := range lanes {
			closeLane(lane)
		}
	}()
}

func (c *Client) detach(h host.Host) []*clientLane {
	c.mu.Lock()
	defer c.mu.Unlock()
	var lanes []*clientLane
	for key, lane := range c.lanes {
		if key.host == h {
			lanes = append(lanes, lane)
			delete(c.lanes, key)
		}
	}
	return lanes
}

func closeLane(lane *clientLane) {
	lane.mu.Lock()
	defer lane.mu.Unlock()
	if lane.stream != nil {
		lane.stream.close()
		lane.stream = nil
	}
	lane.retryAt = time.Time{}
}

func (c *Client) expire(ctx context.Context) {
	defer close(c.done)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.mu.Lock()
			lanes := make([]*clientLane, 0, len(c.lanes))
			for _, lane := range c.lanes {
				lanes = append(lanes, lane)
			}
			c.mu.Unlock()
			for _, lane := range lanes {
				if !lane.mu.TryLock() {
					continue
				}
				if lane.stream != nil && time.Since(lane.usedAt) > 20*time.Second {
					lane.stream.close()
					lane.stream = nil
				}
				lane.mu.Unlock()
			}
		}
	}
}

func (c *Client) Close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.cancel()
	<-c.done
	c.mu.Lock()
	hosts := map[host.Host]bool{}
	for key := range c.lanes {
		hosts[key.host] = true
	}
	c.mu.Unlock()
	for h := range hosts {
		c.Forget(h)
	}
}
