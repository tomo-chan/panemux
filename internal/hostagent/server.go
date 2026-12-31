package hostagent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/hostagent/hostagentpb"
	"panemux/internal/relay"
)

const Protocol = 4
const RPCTimeout = 5 * time.Second
const maxMessage = 16 << 20
const serverShutdownGrace = time.Second

const (
	agentKeepaliveEvery   = 15 * time.Second
	agentKeepaliveTimeout = 5 * time.Second
)

type Request struct {
	Op   string `json:"op"`
	Host string `json:"host,omitempty"`
	ID   uint64 `json:"id,omitempty"`
	Full bool   `json:"full,omitempty"`
}

// Message wraps the existing task structures, preserving their internal-only metadata.
type Message struct {
	ServerTime      *time.Time                                  `json:"server_time,omitempty"`
	ObservedAt      *time.Time                                  `json:"observed_at,omitempty"`
	UnreadableNames []string                                    `json:"unreadable_names,omitempty"`
	Availability    map[domainagent.ID]domainagent.Availability `json:"availability,omitempty"`
	Op              string                                      `json:"op"`
	Host            domainagent.HostResult                      `json:"host"`
	Tasks           []domainagent.Task                          `json:"tasks,omitempty"`
	BoardAgents     []domainagent.BoardAgent                    `json:"board_agents,omitempty"`
	Logs            []*domainagent.LogVersion                   `json:"logs,omitempty"`
	ID              uint64                                      `json:"id,omitempty"`
	Protocol        int                                         `json:"protocol"`
}

type ServerOptions struct {
	Collect func(context.Context, bool) domainagent.Observation
	// Write is the agent's relay-write sink. Nil means this process cannot
	// accept relay writes; the RPC then reports Unimplemented.
	Write func(context.Context, relay.Write) error
	// Members is the agent's local agmsg roster port. Nil makes Roster
	// report Unimplemented.
	Members func(context.Context, string) ([]string, error)
	// StartRelay composes one team relay session over transport. Nil makes
	// the relay stream report Unimplemented.
	StartRelay  RelaySessionFactory
	Interval    time.Duration
	IdleTimeout time.Duration
}

type observationLane struct {
	subscribers map[chan domainagent.Observation]bool
	cancel      context.CancelFunc
	latest      *domainagent.Observation
}

type subscriptionState struct {
	observedAt *time.Time
	sequence   uint64
}

type Server struct {
	lanes         [2]observationLane
	idleSince     time.Time
	subscriptions map[string]subscriptionState
	relaySessions map[string]bool
	opts          ServerOptions
	collectors    sync.WaitGroup
	clients       int
	mu            sync.Mutex
}

func NewServer(opts ServerOptions) *Server {
	if opts.Interval <= 0 {
		opts.Interval = 5 * time.Second
	}
	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = 5 * time.Minute
	}
	return &Server{
		opts:          opts,
		idleSince:     time.Now(),
		subscriptions: map[string]subscriptionState{},
		relaySessions: map[string]bool{},
	}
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

type countingListener struct {
	net.Listener
	server *Server
}

func (l *countingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, fmt.Errorf("accept agent client: %w", err)
	}
	l.server.mu.Lock()
	l.server.clients++
	l.server.mu.Unlock()
	return &countingConn{Conn: conn, server: l.server}, nil
}

type countingConn struct {
	net.Conn
	server *Server
	once   sync.Once
}

func (c *countingConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() {
		c.server.mu.Lock()
		c.server.clients--
		c.server.idleSince = time.Now()
		c.server.mu.Unlock()
	})
	return err //nolint:wrapcheck // preserve the underlying connection close error
}

type hostAgentService struct {
	hostagentpb.UnimplementedHostAgentServer
	server *Server
	ctx    context.Context
	stop   context.CancelFunc
}

func stopGRPCServerWhen(ctx context.Context, grpcServer *grpc.Server) {
	<-ctx.Done()
	graceful := make(chan struct{})
	go func() {
		grpcServer.GracefulStop()
		close(graceful)
	}()
	timer := time.NewTimer(serverShutdownGrace)
	defer timer.Stop()
	select {
	case <-graceful:
	case <-timer.C:
		grpcServer.Stop()
		<-graceful
	}
}

func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	serverCtx, cancel := context.WithCancel(ctx)
	grpcServer := grpc.NewServer(
		grpc.MaxRecvMsgSize(maxMessage),
		grpc.MaxSendMsgSize(maxMessage),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time:    agentKeepaliveEvery,
			Timeout: agentKeepaliveTimeout,
		}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             agentKeepaliveEvery,
			PermitWithoutStream: true,
		}),
	)
	hostagentpb.RegisterHostAgentServer(grpcServer, &hostAgentService{server: s, ctx: serverCtx, stop: cancel})
	stopping := make(chan struct{})
	go func() {
		defer close(stopping)
		stopGRPCServerWhen(serverCtx, grpcServer)
	}()
	idle := time.NewTicker(min(s.opts.IdleTimeout, time.Second))
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		defer idle.Stop()
		for {
			select {
			case <-serverCtx.Done():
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
	serveErr := grpcServer.Serve(&countingListener{Listener: listener, server: s})
	stopped := serverCtx.Err() != nil
	cancel()
	grpcServer.Stop()
	<-stopping
	<-monitorDone
	_ = listener.Close()
	s.collectors.Wait()
	if serveErr == nil || stopped {
		return nil //nolint:nilerr // a listener failure racing caller cancellation is still shutdown
	}
	return fmt.Errorf("serve agent client: %w", serveErr)
}

func (s *hostAgentService) Hello(context.Context, *hostagentpb.HelloRequest) (*hostagentpb.HelloResponse, error) {
	return &hostagentpb.HelloResponse{Protocol: Protocol, ServerTime: timestamppb.Now()}, nil
}

func (s *hostAgentService) registerSubscription(id string) bool {
	s.server.mu.Lock()
	defer s.server.mu.Unlock()
	if _, exists := s.server.subscriptions[id]; exists {
		return false
	}
	s.server.subscriptions[id] = subscriptionState{}
	return true
}

func (s *hostAgentService) noteObservation(id string, at *time.Time, sequence uint64) {
	s.server.mu.Lock()
	defer s.server.mu.Unlock()
	if state, exists := s.server.subscriptions[id]; exists {
		state.observedAt = at
		state.sequence = sequence
		s.server.subscriptions[id] = state
	}
}

func (s *hostAgentService) unregisterSubscription(id string) {
	s.server.mu.Lock()
	defer s.server.mu.Unlock()
	delete(s.server.subscriptions, id)
}

func statusError(code codes.Code, message string) error {
	return status.Error(code, message) //nolint:wrapcheck // preserve the gRPC status code
}

func (s *hostAgentService) Subscribe(
	req *hostagentpb.SubscribeRequest, stream hostagentpb.HostAgent_SubscribeServer,
) error {
	if len(req.GetHost()) > 1024 || req.GetSubscriptionId() == "" || len(req.GetSubscriptionId()) > 128 {
		return statusError(codes.InvalidArgument, "invalid observation subscription")
	}
	if !s.registerSubscription(req.GetSubscriptionId()) {
		return statusError(codes.AlreadyExists, "duplicate observation subscription")
	}
	defer s.unregisterSubscription(req.GetSubscriptionId())
	if err := stream.SendHeader(metadata.MD{}); err != nil {
		return fmt.Errorf("open observation subscription: %w", err)
	}
	updates, unsubscribe := s.server.subscribe(s.ctx, req.GetFull())
	defer unsubscribe()
	var previous []byte
	var sequence uint64
	for {
		select {
		case <-stream.Context().Done():
			return nil
		case <-s.ctx.Done():
			return nil
		case observation := <-updates:
			var err error
			var sent bool
			previous, sent, err = sendSnapshot(stream, observation, req.GetHost(), previous, sequence+1)
			if err != nil {
				return err
			}
			if sent {
				sequence++
			}
			s.noteObservation(req.GetSubscriptionId(), observation.CollectedAt(), sequence)
		}
	}
}

func (s *hostAgentService) Ping(
	_ context.Context, req *hostagentpb.PingRequest,
) (*hostagentpb.Pong, error) {
	s.server.mu.Lock()
	state, exists := s.server.subscriptions[req.GetSubscriptionId()]
	s.server.mu.Unlock()
	if req.GetSubscriptionId() == "" || !exists {
		return nil, statusError(codes.NotFound, "unknown observation subscription")
	}
	return &hostagentpb.Pong{
		Id: req.GetId(), ObservedAt: protoTime(state.observedAt), SnapshotSequence: state.sequence,
	}, nil
}

func (s *hostAgentService) Stop(
	_ context.Context, req *hostagentpb.StopRequest,
) (*hostagentpb.StopResponse, error) {
	go s.stop()
	return &hostagentpb.StopResponse{Id: req.GetId()}, nil
}

// WriteRelayMessage accepts one relay write into this host's agmsg store.
// Shape violations are InvalidArgument because retrying them can never
// succeed; sink failures are Unavailable because the write may commit on a
// later attempt (the sink's own dedupe record is what makes that retry safe).
func (s *hostAgentService) WriteRelayMessage(
	ctx context.Context, req *hostagentpb.RelayWriteRequest,
) (*hostagentpb.RelayWriteResponse, error) {
	if s.server.opts.Write == nil {
		return nil, statusError(codes.Unimplemented, "agent does not accept relay writes")
	}
	write := relay.Write{
		Source: relay.Source{Host: req.GetSourceHost(), Team: req.GetSourceTeam(), RowID: req.GetSourceRowId()},
		Team:   req.GetTeam(), From: req.GetFrom(), To: req.GetTo(), Body: req.GetBody(),
	}
	if err := relay.ValidateWrite(write); err != nil {
		return nil, statusError(codes.InvalidArgument, err.Error())
	}
	if err := s.server.opts.Write(ctx, write); err != nil {
		if errors.Is(err, relay.ErrInvalidWrite) {
			return nil, statusError(codes.InvalidArgument, err.Error())
		}
		return nil, statusError(codes.Unavailable, err.Error())
	}
	return &hostagentpb.RelayWriteResponse{}, nil
}

func observationMessage(observation domainagent.Observation, host string) Message {
	result, list := observation.Snapshot(host)
	msg := Message{Host: result, Tasks: list, BoardAgents: result.BoardAgents,
		Availability: result.CollectAvailability}
	for _, file := range result.UnreadableStateFiles {
		msg.UnreadableNames = append(msg.UnreadableNames, file.SourceName)
	}
	for _, task := range list {
		msg.Logs = append(msg.Logs, task.Log)
	}
	return msg
}

func validWireTime(at *timestamppb.Timestamp) error {
	if at == nil {
		return nil
	}
	if err := at.CheckValid(); err != nil {
		return fmt.Errorf("invalid observation timestamp: %w", err)
	}
	return nil
}

func validateSnapshotTimestamps(snapshot *hostagentpb.Snapshot) error {
	if snapshot == nil {
		return errors.New("missing observation snapshot")
	}
	if err := validWireTime(snapshot.GetHost().GetCollectedAt()); err != nil {
		return err
	}
	for _, task := range snapshot.GetTasks() {
		if err := validWireTime(task.GetStatusSince()); err != nil {
			return err
		}
		if err := validWireTime(task.GetStartedAt()); err != nil {
			return err
		}
	}
	return nil
}

func snapshotState(snapshot *hostagentpb.Snapshot) ([]byte, error) {
	if err := validateSnapshotTimestamps(snapshot); err != nil {
		return nil, fmt.Errorf("encode observation: %w", err)
	}
	comparison, ok := proto.Clone(snapshot).(*hostagentpb.Snapshot)
	if !ok { //coverage:exempt proto.Clone of a generated protobuf message always returns that message type
		return nil, errors.New("clone observation snapshot")
	}
	if comparison.Host != nil {
		comparison.Host.CollectedAt = nil
	}
	state, err := proto.MarshalOptions{Deterministic: true}.Marshal(comparison)
	if err != nil {
		return nil, fmt.Errorf("encode observation: %w", err)
	}
	return state, nil
}

func sendSnapshot(
	stream hostagentpb.HostAgent_SubscribeServer,
	observation domainagent.Observation,
	host string,
	previous []byte,
	sequence uint64,
) ([]byte, bool, error) {
	snapshot := snapshotToProto(observationMessage(observation, host))
	state, err := snapshotState(snapshot)
	if err != nil {
		return previous, false, err
	}
	if bytes.Equal(previous, state) {
		return previous, false, nil
	}
	snapshot.Sequence = sequence
	if err = stream.Send(snapshot); err != nil {
		return previous, false, fmt.Errorf("write agent snapshot: %w", err)
	}
	return state, true, nil
}
