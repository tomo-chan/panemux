package hostagent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/protobuf/proto"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
	"panemux/internal/hostagent/hostagentpb"
	"panemux/internal/ports"
)

var ErrSnapshotPending = errors.New("agent snapshot is not ready")

const connectionTimeout = 15 * time.Second
const snapshotTimeout = 15 * time.Second

type hostConnection struct {
	rpc           hostagentpb.HostAgentClient
	grpcConn      *grpc.ClientConn
	cancel        context.CancelFunc
	ctx           context.Context
	clockOffset   time.Duration
	refs          int
	closed        bool
	agentProtocol int32
	mu            sync.Mutex
}

func (c *hostConnection) acquire() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	c.refs++
	return true
}

func (c *hostConnection) release() {
	c.mu.Lock()
	c.refs--
	shouldClose := c.refs == 0 && !c.closed
	if shouldClose {
		c.closed = true
	}
	c.mu.Unlock()
	if shouldClose {
		c.cancel()
		_ = c.grpcConn.Close()
	}
}

func (c *hostConnection) forceClose() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.mu.Unlock()
	c.cancel()
	_ = c.grpcConn.Close()
}

type contextOnlyConn struct {
	net.Conn
}

func (c contextOnlyConn) SetDeadline(time.Time) error      { return nil }
func (c contextOnlyConn) SetReadDeadline(time.Time) error  { return nil }
func (c contextOnlyConn) SetWriteDeadline(time.Time) error { return nil }

type stream struct {
	conn           *hostConnection
	rpcStream      hostagentpb.HostAgent_SubscribeClient
	cancel         context.CancelFunc
	observedAt     *time.Time
	err            error
	changed        chan struct{}
	latest         *Message
	recorder       ports.DiagnosticsRecorder
	host           string
	subscriptionID string
	sequence       uint64
	latestSequence uint64
	pongSequence   uint64
	once           sync.Once
	mu             sync.Mutex
}

var subscriptionSequence atomic.Uint64

func subscriptionRandomness() string {
	var random [16]byte
	_, _ = rand.Read(random[:])
	return hex.EncodeToString(random[:])
}

func waitForConnection(ctx context.Context, conn *grpc.ClientConn) error {
	conn.Connect()
	for {
		state := conn.GetState()
		if state == connectivity.Ready {
			return nil
		}
		if !conn.WaitForStateChange(ctx, state) {
			return fmt.Errorf("wait for agent connection: %w", ctx.Err())
		}
	}
}

func (c *Client) openConnection(ctx context.Context, h host.Host, path string) (*hostConnection, error) {
	grpcConn, err := grpc.NewClient("passthrough:///hostagent",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{
			Time:                agentKeepaliveEvery,
			Timeout:             agentKeepaliveTimeout,
			PermitWithoutStream: true,
		}),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxMessage), grpc.MaxCallSendMsgSize(maxMessage)),
		grpc.WithContextDialer(func(dialCtx context.Context, _ string) (net.Conn, error) {
			dialCtx, cancel := context.WithTimeout(dialCtx, connectionTimeout)
			defer cancel()
			if h == host.Local {
				return dialLocal(dialCtx, path)
			}
			if c.dial == nil {
				return nil, errors.New("SSH streamlocal unavailable")
			}
			conn, err := c.dial(dialCtx, h, path)
			if err != nil {
				return nil, err
			}
			return contextOnlyConn{Conn: conn}, nil
		}))
	if err != nil { //coverage:exempt grpc.NewClient validates only this fixed valid target and option set
		return nil, fmt.Errorf("agent gRPC channel: %w", err)
	}
	connectCtx, cancelConnect := context.WithTimeout(ctx, connectionTimeout)
	err = waitForConnection(connectCtx, grpcConn)
	cancelConnect()
	if err != nil {
		_ = grpcConn.Close()
		return nil, fmt.Errorf("agent streamlocal: %w", err)
	}
	rpc := hostagentpb.NewHostAgentClient(grpcConn)
	helloCtx, cancelHello := context.WithTimeout(ctx, RPCTimeout)
	hello, err := rpc.Hello(helloCtx, &hostagentpb.HelloRequest{})
	cancelHello()
	if err != nil {
		_ = grpcConn.Close()
		return nil, fmt.Errorf("agent hello: %w", err)
	}
	if dispositionForProtocolAt(int(hello.GetProtocol()), int(c.currentProtocol)) != protocolGRPC {
		_ = grpcConn.Close()
		return nil, fmt.Errorf("%w: agent protocol %d", ErrProtocol, hello.GetProtocol())
	}
	serverTime, err := wireTime(hello.GetServerTime())
	if err != nil {
		_ = grpcConn.Close()
		return nil, fmt.Errorf("agent hello: %w", err)
	}
	connCtx, cancel := context.WithCancel(context.Background())
	result := &hostConnection{
		rpc: rpc, agentProtocol: hello.GetProtocol(), grpcConn: grpcConn, cancel: cancel, ctx: connCtx,
	}
	if serverTime != nil {
		result.clockOffset = time.Since(*serverTime)
	}
	return result, nil
}

func (c *Client) connectionFor(ctx context.Context, h host.Host, path string) (*hostConnection, error) {
	c.connMu.Lock()
	existing := c.connections[h]
	c.connMu.Unlock()
	if existing != nil && existing.acquire() {
		return existing, nil
	}
	if existing != nil {
		c.connMu.Lock()
		if c.connections[h] == existing {
			delete(c.connections, h)
		}
		c.connMu.Unlock()
	}
	opened, err := c.openConnection(ctx, h, path)
	if err != nil {
		return nil, err
	}
	c.connMu.Lock()
	if current := c.connections[h]; current != nil && current.acquire() {
		c.connMu.Unlock()
		opened.forceClose()
		return current, nil
	}
	if !opened.acquire() { //coverage:exempt a newly opened connection starts open, so its first acquire always succeeds
		c.connMu.Unlock()
		opened.forceClose()
		return nil, errors.New("agent gRPC channel closed")
	}
	c.connections[h] = opened
	c.connMu.Unlock()
	return opened, nil
}

func newStream(
	handshakeCtx context.Context, conn *hostConnection, name string, full bool, recorders ...ports.DiagnosticsRecorder,
) (*stream, error) {
	streamCtx, cancel := context.WithCancel(conn.ctx)
	id := fmt.Sprintf("observation-%s-%d", subscriptionRandomness(), subscriptionSequence.Add(1))
	rpcStream, err := conn.rpc.Subscribe(streamCtx, &hostagentpb.SubscribeRequest{
		Host: name, Full: full, SubscriptionId: id,
	})
	if err != nil {
		cancel()
		return nil, fmt.Errorf("subscribe agent: %w", err)
	}
	headerDone := make(chan error, 1)
	go func() {
		_, headerErr := rpcStream.Header()
		headerDone <- headerErr
	}()
	select {
	case err = <-headerDone:
		if err != nil {
			cancel()
			return nil, fmt.Errorf("subscribe agent: %w", err)
		}
	case <-handshakeCtx.Done():
		cancel()
		return nil, fmt.Errorf("subscribe agent: %w", handshakeCtx.Err())
	}
	var recorder ports.DiagnosticsRecorder
	if len(recorders) > 0 {
		recorder = recorders[0]
	}
	result := &stream{
		conn: conn, rpcStream: rpcStream, cancel: cancel, changed: make(chan struct{}), subscriptionID: id,
		recorder: recorder, host: name,
	}
	go result.read()
	return result, nil
}

func (s *stream) read() {
	for {
		snapshot, recvErr := s.rpcStream.Recv()
		if recvErr == nil && s.recorder != nil {
			s.recorder.RecordTraffic(
				s.host, ports.DiagnosticObservation, proto.Size(snapshot), ports.DiagnosticBlockedUnmeasured,
			)
		}
		s.mu.Lock()
		if recvErr != nil {
			s.err = fmt.Errorf("read agent: %w", recvErr)
		} else {
			msg, err := messageFromProto(snapshot)
			if err != nil {
				s.err = fmt.Errorf("decode agent: %w", err)
			} else {
				adjustObservationClock(&msg, s.conn.clockOffset)
				s.latest = &msg
				s.latestSequence = snapshot.GetSequence()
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
	s.sequence++
	pong, err := s.conn.rpc.Ping(ctx, &hostagentpb.PingRequest{Id: s.sequence, SubscriptionId: s.subscriptionID})
	if err != nil {
		return fmt.Errorf("agent ping: %w", err)
	}
	if pong.GetId() != s.sequence {
		return errors.New("agent ping: mismatched pong")
	}
	observedAt, err := wireTime(pong.GetObservedAt())
	if err != nil {
		return fmt.Errorf("agent ping: %w", err)
	}
	s.mu.Lock()
	s.pongSequence = pong.GetSnapshotSequence()
	if observedAt != nil {
		at := observedAt.Add(s.conn.clockOffset)
		s.observedAt = &at
	} else {
		s.observedAt = nil
	}
	s.mu.Unlock()
	return nil
}

func (s *stream) snapshot(ctx context.Context) (Message, error) {
	for {
		s.mu.Lock()
		msg, err, changed, at := s.latest, s.err, s.changed, s.observedAt
		latestSequence, pongSequence := s.latestSequence, s.pongSequence
		s.mu.Unlock()
		if err != nil {
			return Message{}, err
		}
		if msg != nil && latestSequence >= pongSequence {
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

func (s *stream) close() {
	s.once.Do(func() {
		s.cancel()
		s.conn.release()
	})
}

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
	tool            *Tool
	dial            func(context.Context, host.Host, string) (net.Conn, error)
	lanes           map[clientKey]*clientLane
	connections     map[host.Host]*hostConnection
	cancel          context.CancelFunc
	done            chan struct{}
	diagnostics     ports.DiagnosticsRecorder
	mu              sync.Mutex
	connMu          sync.Mutex
	closed          bool
	currentProtocol int32
}

func NewClient(
	tool *Tool, dial func(context.Context, host.Host, string) (net.Conn, error),
	recorders ...ports.DiagnosticsRecorder,
) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	client := &Client{tool: tool, currentProtocol: Protocol, dial: dial, lanes: map[clientKey]*clientLane{},
		connections: map[host.Host]*hostConnection{}, cancel: cancel, done: make(chan struct{})}
	if len(recorders) > 0 {
		client.diagnostics = recorders[0]
	}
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
	lane, err := c.lane(clientKey{host.Host(name), full})
	if err != nil {
		return domainagent.HostResult{}, nil, err
	}
	lane.mu.Lock()
	defer lane.mu.Unlock()
	if lane.stream == nil && time.Now().Before(lane.retryAt) {
		return domainagent.HostResult{}, nil, lane.err
	}
	msg, err := c.observe(ctx, lane, host.Host(name), full)
	if err != nil {
		if errors.Is(err, ErrSnapshotPending) {
			lane.usedAt = time.Now()
			c.tool.observationFallback(host.Host(name), full, err)
			return domainagent.HostResult{}, nil, err
		}
		if lane.stream != nil {
			lane.stream.close()
			lane.stream = nil
		}
		lane.err = err
		lane.retryAt = time.Now().Add(time.Minute)
		c.tool.observationFallback(host.Host(name), full, err)
		return domainagent.HostResult{}, nil, err
	}
	lane.usedAt = time.Now()
	if msg.Host.Status != domainagent.HostOK {
		err = fmt.Errorf("agent collection failed: %s", msg.Host.Error)
		c.tool.observationFallback(host.Host(name), full, err)
		return domainagent.HostResult{}, nil, err
	}
	c.tool.observationFallback(host.Host(name), full, nil)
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

func (c *Client) observe(ctx context.Context, lane *clientLane, h host.Host, full bool) (Message, error) {
	if lane.stream == nil {
		startCtx, cancelStart := context.WithTimeout(ctx, connectionTimeout)
		path, err := c.tool.start(startCtx, h)
		cancelStart()
		if err != nil {
			return Message{}, err
		}
		conn, err := c.connectionFor(ctx, h, path)
		if err != nil {
			return Message{}, err
		}
		streamCtx, cancelStream := context.WithTimeout(ctx, RPCTimeout)
		lane.stream, err = newStream(streamCtx, conn, string(h), full, c.diagnostics)
		cancelStream()
		if err != nil {
			conn.release()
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
