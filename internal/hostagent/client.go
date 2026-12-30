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

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
)

var ErrSnapshotPending = errors.New("agent snapshot is not ready")

const connectionTimeout = 15 * time.Second
const snapshotTimeout = 15 * time.Second

type stream struct {
	observedAt  *time.Time
	conn        net.Conn
	err         error
	changed     chan struct{}
	latest      *Message
	pong        uint64
	sequence    uint64
	clockOffset time.Duration
	mu          sync.Mutex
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
	if hello.ServerTime != nil {
		result.clockOffset = time.Since(*hello.ServerTime)
	}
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
				adjustObservationClock(&msg, s.clockOffset)
				s.latest = &msg
			case opPong:
				s.pong = msg.ID
				if msg.ObservedAt != nil {
					at := msg.ObservedAt.Add(s.clockOffset)
					s.observedAt = &at
				}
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
	if err := s.ping(ctx); err != nil {
		return Message{}, err
	}
	snapshotCtx, cancel := context.WithTimeout(ctx, snapshotTimeout)
	defer cancel()
	return s.snapshot(snapshotCtx)
}

// pingTimeout and idleSweepEvery are variables only so tests can shorten them.
var (
	pingTimeout    = RPCTimeout
	idleSweepEvery = 5 * time.Second
)

func (s *stream) ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	abort := context.AfterFunc(ctx, func() { _ = s.conn.Close() })
	defer abort()
	s.sequence++
	if err := json.NewEncoder(s.conn).Encode(Request{Op: opPing, ID: s.sequence}); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("agent ping: %w", ctx.Err())
		}
		return fmt.Errorf("agent ping: %w", err)
	}
	for {
		s.mu.Lock()
		pong, err, changed := s.pong, s.err, s.changed
		s.mu.Unlock()
		if ctx.Err() != nil {
			return fmt.Errorf("agent ping: %w", ctx.Err())
		}
		if err != nil {
			return err
		}
		if pong == s.sequence {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("agent ping: %w", ctx.Err())
		case <-changed:
		}
	}
}

func (s *stream) snapshot(ctx context.Context) (Message, error) {
	for {
		s.mu.Lock()
		msg, err, changed, at := s.latest, s.err, s.changed, s.observedAt
		s.mu.Unlock()
		if err != nil {
			return Message{}, err
		}
		if msg != nil {
			snapshot := *msg
			snapshot.Tasks = slices.Clone(msg.Tasks)
			snapshot.Host.UnreadableStateFiles = slices.Clone(msg.Host.UnreadableStateFiles)
			if at != nil && (snapshot.Host.CollectedAt == nil || at.After(*snapshot.Host.CollectedAt)) {
				snapshot.Host.CollectedAt = at
			}
			return snapshot, nil
		}
		select {
		case <-ctx.Done():
			return Message{}, fmt.Errorf("%w: %w", ErrSnapshotPending, ctx.Err())
		case <-changed:
		}
	}
}

func (s *stream) close() { _ = s.conn.Close() }

type clientKey struct {
	host     host.Host
	endpoint string
	full     bool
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
	dial   func(context.Context, host.Host, string, string) (net.Conn, error)
	lanes  map[clientKey]*clientLane
	cancel context.CancelFunc
	done   chan struct{}
	mu     sync.Mutex
	closed bool
}

func NewClient(tool *Tool, dial func(context.Context, host.Host, string, string) (net.Conn, error)) *Client {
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

func (c *Client) Observe(
	ctx context.Context, name string, full bool,
) (domainagent.HostResult, []domainagent.Task, error) {
	h := host.Host(name)
	endpoint, err := c.tool.confirmedEndpoint(ctx, h)
	if err != nil {
		return domainagent.HostResult{}, nil, err
	}
	lane, err := c.lane(clientKey{host: h, endpoint: endpoint, full: full})
	if err != nil {
		return domainagent.HostResult{}, nil, err
	}
	lane.mu.Lock()
	defer lane.mu.Unlock()
	if lane.stream == nil && time.Now().Before(lane.retryAt) {
		return domainagent.HostResult{}, nil, lane.err
	}
	msg, err := c.observe(ctx, lane, h, endpoint, full)
	if err != nil {
		if errors.Is(err, ErrSnapshotPending) {
			lane.usedAt = time.Now()
			c.tool.observationFallback(h, endpoint, full, err)
			return domainagent.HostResult{}, nil, err
		}
		if lane.stream != nil {
			lane.stream.close()
			lane.stream = nil
		}
		lane.err = err
		lane.retryAt = time.Now().Add(time.Minute)
		c.tool.observationFallback(h, endpoint, full, err)
		return domainagent.HostResult{}, nil, err
	}
	lane.usedAt = time.Now()
	if msg.Host.Status != domainagent.HostOK {
		err = fmt.Errorf("agent collection failed: %s", msg.Host.Error)
		c.tool.observationFallback(h, endpoint, full, err)
		return domainagent.HostResult{}, nil, err
	}
	c.tool.observationFallback(h, endpoint, full, nil)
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

func adjustObservationClock(msg *Message, offset time.Duration) {
	if msg.Host.CollectedAt == nil {
		return
	}
	for i := range msg.Tasks {
		for _, field := range []**time.Time{&msg.Tasks[i].StatusSince, &msg.Tasks[i].StartedAt} {
			if *field != nil {
				at := (**field).Add(offset)
				*field = &at
			}
		}
	}
	at := msg.Host.CollectedAt.Add(offset)
	msg.Host.CollectedAt = &at
}

func (c *Client) dialAgentEndpoint(ctx context.Context, h host.Host, endpoint string) (net.Conn, error) {
	startCtx, cancelStart := context.WithTimeout(ctx, connectionTimeout)
	// startEndpoint tolerates an empty endpoint for the local host only and
	// fails closed for a remote one, so this is the endpoint-binding boundary
	// even when a caller's validation already rejected an unbound remote write.
	path, err := c.tool.startEndpoint(startCtx, h, endpoint)
	cancelStart()
	if err != nil {
		return nil, err
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, connectionTimeout)
	var conn net.Conn
	if h == host.Local {
		conn, err = dialLocal(dialCtx, path)
	} else if c.dial != nil {
		conn, err = c.dial(dialCtx, h, path, endpoint)
	} else {
		err = errors.New("SSH streamlocal unavailable")
	}
	cancelDial()
	if err != nil {
		return nil, fmt.Errorf("agent streamlocal: %w", err)
	}
	return conn, nil
}

func (c *Client) observe(
	ctx context.Context, lane *clientLane, h host.Host, endpoint string, full bool,
) (Message, error) {
	if lane.stream == nil {
		conn, err := c.dialAgentEndpoint(ctx, h, endpoint)
		if err != nil {
			return Message{}, err
		}
		helloCtx, cancelHello := context.WithTimeout(ctx, RPCTimeout)
		lane.stream, err = newStream(helloCtx, conn, string(h), full)
		cancelHello()
		if err != nil {
			return Message{}, err
		}
	}
	return lane.stream.observe(ctx)
}

// Write sends one board write over a short-lived agent connection. Unlike the
// observation lanes this RPC is not cached: its result is the durable agent-side
// write acknowledgment itself, and the server serializes duplicate suppression.
func validateEndpointBoundWrite(name, endpoint string, write WriteRequest) error {
	if err := validateBoardWrite(write); err != nil {
		return err
	}
	if host.Host(name) != host.Local && endpoint == "" {
		return errors.New("confirmed destination endpoint is required for an agent write")
	}
	return nil
}

func (c *Client) Write(ctx context.Context, name, endpoint string, write WriteRequest) error {
	if err := validateEndpointBoundWrite(name, endpoint, write); err != nil {
		return err
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return errors.New("agent client is closed")
	}
	conn, err := c.dialAgentEndpoint(ctx, host.Host(name), endpoint)
	if err != nil {
		return err
	}
	defer conn.Close()
	writeCtx, cancel := context.WithTimeout(ctx, connectionTimeout)
	defer cancel()
	abort := context.AfterFunc(writeCtx, func() { _ = conn.Close() })
	defer abort()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 4096), maxMessage)
	hello, err := scanMessage(scanner)
	if err == nil && hello.Op != opHello {
		err = errors.New("invalid agent greeting")
	}
	if err != nil {
		if writeCtx.Err() != nil {
			return fmt.Errorf("agent write greeting: %w", writeCtx.Err())
		}
		return fmt.Errorf("agent write greeting: %w", err)
	}
	const writeRequestID = 1
	if writeErr := json.NewEncoder(conn).Encode(Request{Op: opWrite, ID: writeRequestID, Write: &write}); writeErr != nil {
		if writeCtx.Err() != nil {
			return fmt.Errorf("send agent write: %w", writeCtx.Err())
		}
		return fmt.Errorf("send agent write: %w", writeErr)
	}
	msg, err := scanMessage(scanner)
	if err != nil {
		if writeCtx.Err() != nil {
			return fmt.Errorf("read agent write result: %w", writeCtx.Err())
		}
		return fmt.Errorf("read agent write result: %w", err)
	}
	if msg.Op != opWriteResult || msg.ID != writeRequestID {
		return errors.New("unexpected agent message while waiting for write result")
	}
	if msg.Error != "" {
		return fmt.Errorf("agent board write: %s", msg.Error)
	}
	return nil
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
	ticker := time.NewTicker(idleSweepEvery)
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
