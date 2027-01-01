package hostagent

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
	"panemux/internal/hostagent/hostagentpb"
	"panemux/internal/relay"
)

type oneRowRelaySession struct {
	transport relay.RelayTransport
	ack       chan relay.Ack
	row       relay.OutgoingRow
}

func (s *oneRowRelaySession) Run(ctx context.Context) error {
	ack, err := s.transport.Deliver(ctx, s.row)
	if err != nil {
		return err
	}
	select {
	case s.ack <- ack:
	default:
	}
	<-ctx.Done()
	return ctx.Err()
}

func relayTestRow() relay.OutgoingRow {
	return relay.OutgoingRow{Seq: 1, Row: relay.HistoryRow{
		At: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC), ID: "row-1", Team: "panemux",
		From: "alice", To: "bob@ssh:dev", Body: "payload",
	}}
}

type relayStreamTestOutbox struct {
	rows []relay.HistoryRow
	mu   sync.Mutex
}

func (o *relayStreamTestOutbox) Members(context.Context, string) ([]string, error) {
	return []string{"alice"}, nil
}

func (o *relayStreamTestOutbox) Send(context.Context, string, string, string, string) error {
	return nil
}

func (o *relayStreamTestOutbox) Messages(
	_ context.Context, _ string, beforeID string, limit int,
) ([]relay.HistoryRow, error) {
	o.mu.Lock()
	rows := append([]relay.HistoryRow(nil), o.rows...)
	o.mu.Unlock()
	end := len(rows)
	if beforeID != "" {
		anchor := -1
		for i, row := range rows {
			if row.ID == beforeID {
				anchor = i
			}
		}
		if anchor < 0 {
			return nil, errors.New("missing test before id")
		}
		end = anchor
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	return append([]relay.HistoryRow(nil), rows[start:end]...), nil
}

type relayStreamTestCursorStore struct {
	snapshot relay.CursorSnapshot
	present  bool
	mu       sync.Mutex
}

func (s *relayStreamTestCursorStore) Load() (relay.CursorSnapshot, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot, s.present, nil
}

func (s *relayStreamTestCursorStore) Save(snapshot relay.CursorSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshot = snapshot
	s.present = true
	return nil
}

type relayStreamTestLink struct {
	writes  chan relay.Write
	members []string
}

func (l *relayStreamTestLink) Write(_ context.Context, write relay.Write) error {
	l.writes <- write
	return nil
}

func (l *relayStreamTestLink) Members(context.Context, string) ([]string, error) {
	return append([]string(nil), l.members...), nil
}

func oversizedRelayRows() (base, poison, after relay.HistoryRow) {
	at := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	base = relay.HistoryRow{
		At: at, ID: "base", Team: "panemux", From: "alice", To: "bob@ssh:dest", Body: "base",
	}
	poison = base
	poison.ID = "poison"
	poison.Body = strings.Repeat("x", maxMessage)
	after = base
	after.ID = "after"
	after.Body = "after"
	return base, poison, after
}

func serveOversizedRelayPublisher(
	t *testing.T, outbox *relayStreamTestOutbox, store *relayStreamTestCursorStore,
) (string, func()) {
	t.Helper()
	server := NewServer(ServerOptions{
		Collect:  func(context.Context, bool) domainagent.Observation { return nil },
		Interval: time.Hour,
		StartRelay: func(_ context.Context, team string, transport relay.RelayTransport) (RelaySession, error) {
			return relay.NewPublisher(relay.PublisherConfig{
				Team: team, Outbox: outbox, Writer: outbox, Transport: transport,
				Store: store, PageSize: 10, Interval: time.Hour,
			})
		},
	})
	return serveGRPCTestServer(t, server)
}

func oversizedRelayRouter(t *testing.T) (*relay.Router, chan relay.Write, chan relay.Write) {
	t.Helper()
	notices := make(chan relay.Write, 2)
	delivered := make(chan relay.Write, 2)
	source := &relayStreamTestLink{writes: notices}
	destination := &relayStreamTestLink{writes: delivered, members: []string{"bob"}}
	router, err := relay.NewRouter(relay.RouterConfig{
		Team: "panemux",
		Links: func() map[string]relay.DestinationLink {
			return map[string]relay.DestinationLink{"ssh:dev": source, "ssh:dest": destination}
		},
	})
	require.NoError(t, err)
	return router, notices, delivered
}

func requireRelayWrite(t *testing.T, writes <-chan relay.Write, failure string) relay.Write {
	t.Helper()
	select {
	case write := <-writes:
		return write
	case <-time.After(2 * time.Second):
		t.Fatal(failure)
		return relay.Write{}
	}
}

func TestRelayStreamOversizedRowDoesNotBlockFollowingRows(t *testing.T) {
	base, poison, after := oversizedRelayRows()
	outbox := &relayStreamTestOutbox{rows: []relay.HistoryRow{base, poison, after}}
	store := &relayStreamTestCursorStore{
		snapshot: relay.CursorSnapshot{Team: "panemux", RowID: base.ID, RowHash: relay.RowFingerprint(base)},
		present:  true,
	}
	address, shutdown := serveOversizedRelayPublisher(t, outbox, store)
	defer shutdown()
	client, closeClient := writeTestClient(address, writeClientInput{socket: "/runtime/demo/agent.sock"})
	defer closeClient()
	router, notices, delivered := oversizedRelayRouter(t)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	result := make(chan error, 1)
	handler := func(rowCtx context.Context, row relay.HistoryRow) (string, error) {
		return router.HandleRow(rowCtx, "ssh:dev", row)
	}
	go func() { result <- client.Relay(ctx, host.Host("dev"), "panemux", handler) }()

	notice := requireRelayWrite(t, notices, "oversized row did not produce a source notice")
	assert.Equal(t, "incorrect:poison", notice.Source.RowID)
	assert.Equal(t, relay.SystemID, notice.From)
	assert.Equal(t, "alice", notice.To)
	assert.Contains(t, notice.Body, "body")
	assert.Contains(t, notice.Body, "exceeds")

	write := requireRelayWrite(t, delivered, "row behind the oversized row did not arrive")
	assert.Equal(t, "after", write.Source.RowID)
	assert.Equal(t, "after", write.Body)
	cancel()
	select {
	case err := <-result:
		require.Error(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("relay client did not stop")
	}
}

func runRelayStreamRoundTrip(t *testing.T, panemuxProtocol, agentProtocol int32) {
	t.Helper()
	acked := make(chan relay.Ack, 1)
	factory := func(_ context.Context, team string, transport relay.RelayTransport) (RelaySession, error) {
		assert.Equal(t, "panemux", team)
		return &oneRowRelaySession{transport: transport, row: relayTestRow(), ack: acked}, nil
	}
	server := NewServer(ServerOptions{
		Collect:    func(context.Context, bool) domainagent.Observation { return nil },
		StartRelay: factory,
		Interval:   time.Hour,
	})
	server.currentProtocol = agentProtocol
	address, shutdown := serveGRPCTestServer(t, server)
	defer shutdown()
	client, closeClient := writeTestClient(address, writeClientInput{
		socket: "/runtime/demo/agent.sock", protocol: agentProtocol,
	})
	defer closeClient()
	client.currentProtocol = panemuxProtocol
	client.tool.currentProtocol = panemuxProtocol

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handled := make(chan relay.HistoryRow, 1)
	result := make(chan error, 1)
	go func() {
		result <- client.Relay(
			ctx,
			host.Host("dev"),
			"panemux",
			func(_ context.Context, row relay.HistoryRow) (string, error) {
				handled <- row
				return "test-outcome", nil
			},
		)
	}()

	select {
	case row := <-handled:
		assert.Equal(t, "row-1", row.ID)
		assert.Equal(t, "panemux", row.Team)
		assert.Equal(t, "alice", row.From)
		assert.Equal(t, "bob@ssh:dev", row.To)
		assert.Equal(t, "payload", row.Body)
		assert.Equal(t, time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC), row.At)
	case <-time.After(2 * time.Second):
		t.Fatal("client did not receive relay row")
	}
	select {
	case ack := <-acked:
		assert.Equal(t, uint64(1), ack.Seq)
		assert.Equal(t, "row-1", ack.RowID)
		assert.Equal(t, "test-outcome", ack.Outcome)
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive relay ack")
	}
	cancel()
	require.Error(t, <-result)
}

func TestRelayStreamRoundTripCarriesRowAndAck(t *testing.T) {
	runRelayStreamRoundTrip(t, Protocol, Protocol)
}

func TestRelayStreamRoundTripUsesHelloProtocolWithPreviousAgent(t *testing.T) {
	panemuxProtocol := int32(Protocol + 3)
	runRelayStreamRoundTrip(t, panemuxProtocol, panemuxProtocol-1)
}

func openRawRelayStream(t *testing.T, rpc hostagentpb.HostAgentClient, team string) hostagentpb.HostAgent_RelayClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)
	stream, err := rpc.Relay(ctx)
	require.NoError(t, err)
	require.NoError(t, stream.Send(&hostagentpb.RelayEnvelope{
		Kind: &hostagentpb.RelayEnvelope_Open{Open: &hostagentpb.RelayOpen{
			Protocol: Protocol, Team: team,
		}},
	}))
	return stream
}

func TestRelayServerAdmitsOneActiveStreamPerTeam(t *testing.T) {
	block := make(chan struct{})
	factory := func(context.Context, string, relay.RelayTransport) (RelaySession, error) {
		return relaySessionFunc(func(ctx context.Context) error {
			select {
			case <-block:
			case <-ctx.Done():
			}
			return ctx.Err()
		}), nil
	}
	server := NewServer(ServerOptions{StartRelay: factory, Interval: time.Hour})
	address, shutdown := serveGRPCTestServer(t, server)
	defer shutdown()
	defer close(block)
	rpc := writeTestRPC(t, address)

	first := openRawRelayStream(t, rpc, "panemux")
	ready, err := first.Recv()
	require.NoError(t, err)
	require.NotNil(t, ready.GetReady())

	second := openRawRelayStream(t, rpc, "panemux")
	_, err = second.Recv()
	require.Equal(t, codes.AlreadyExists, status.Code(err), err)
}

type relaySessionFunc func(context.Context) error

func (f relaySessionFunc) Run(ctx context.Context) error { return f(ctx) }

func TestRelayServerRejectsBadOpenAndServesRoster(t *testing.T) {
	server := NewServer(ServerOptions{
		StartRelay: func(context.Context, string, relay.RelayTransport) (RelaySession, error) {
			return relaySessionFunc(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }), nil
		},
		Members: func(_ context.Context, team string) ([]string, error) {
			if team == "panemux" {
				return []string{"alice", "bob"}, nil
			}
			return nil, errors.New("unexpected team")
		},
		Interval: time.Hour,
	})
	address, shutdown := serveGRPCTestServer(t, server)
	defer shutdown()
	rpc := writeTestRPC(t, address)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	stream, err := rpc.Relay(ctx)
	require.NoError(t, err)
	require.NoError(t, stream.Send(&hostagentpb.RelayEnvelope{
		Kind: &hostagentpb.RelayEnvelope_Ack{Ack: &hostagentpb.RelayAck{}},
	}))
	_, err = stream.Recv()
	require.Equal(t, codes.InvalidArgument, status.Code(err), err)

	roster, err := rpc.Roster(ctx, &hostagentpb.RosterRequest{Team: "panemux"})
	require.NoError(t, err)
	assert.Equal(t, []string{"alice", "bob"}, roster.GetMembers())
	_, err = rpc.Roster(ctx, &hostagentpb.RosterRequest{Team: "bad/team"})
	require.Equal(t, codes.InvalidArgument, status.Code(err), err)
}

func TestClientRelayRejectsSequenceJump(t *testing.T) {
	row := relayTestRow().Row
	address := serveHostAgentRPCs(t, hostAgentRPCHandlers{
		hello: func(context.Context, *hostagentpb.HelloRequest) (*hostagentpb.HelloResponse, error) {
			return &hostagentpb.HelloResponse{Protocol: Protocol, ServerTime: timestamppb.Now()}, nil
		},
		relay: func(stream hostagentpb.HostAgent_RelayServer) error {
			if _, err := stream.Recv(); err != nil {
				return err
			}
			if err := stream.Send(&hostagentpb.RelayEnvelope{
				Kind: &hostagentpb.RelayEnvelope_Ready{Ready: &hostagentpb.RelayReady{}},
			}); err != nil {
				return err
			}
			return stream.Send(&hostagentpb.RelayEnvelope{Kind: &hostagentpb.RelayEnvelope_Row{Row: &hostagentpb.RelayRow{
				Seq: 3, RowId: row.ID, Team: row.Team, From: row.From, To: row.To, Body: row.Body, At: timestamppb.New(row.At),
			}}})
		},
	})
	client, closeClient := writeTestClient(address, writeClientInput{socket: "/runtime/demo/agent.sock"})
	defer closeClient()
	err := client.Relay(
		context.Background(),
		host.Host("dev"),
		"panemux",
		func(context.Context, relay.HistoryRow) (string, error) {
			return relay.OutcomeDelivered, nil
		},
	)
	require.ErrorContains(t, err, "sequence jumped")
}

func TestClientRelayRejectsWrongTeamAndEmptyRowID(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*hostagentpb.RelayRow)
		want   string
	}{
		{
			name:   "wrong team",
			mutate: func(row *hostagentpb.RelayRow) { row.Team = "other" },
			want:   "does not match stream team",
		},
		{name: "empty row id", mutate: func(row *hostagentpb.RelayRow) { row.RowId = "" }, want: "row ID must not be empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := relayTestRow().Row
			address := serveHostAgentRPCs(t, hostAgentRPCHandlers{
				hello: func(context.Context, *hostagentpb.HelloRequest) (*hostagentpb.HelloResponse, error) {
					return &hostagentpb.HelloResponse{Protocol: Protocol, ServerTime: timestamppb.Now()}, nil
				},
				relay: func(stream hostagentpb.HostAgent_RelayServer) error {
					if _, err := stream.Recv(); err != nil {
						return err
					}
					if err := stream.Send(&hostagentpb.RelayEnvelope{
						Kind: &hostagentpb.RelayEnvelope_Ready{Ready: &hostagentpb.RelayReady{}},
					}); err != nil {
						return err
					}
					row := &hostagentpb.RelayRow{
						Seq:   1,
						RowId: source.ID,
						Team:  source.Team,
						From:  source.From,
						To:    source.To,
						Body:  source.Body,
						At:    timestamppb.New(source.At),
					}
					test.mutate(row)
					return stream.Send(&hostagentpb.RelayEnvelope{Kind: &hostagentpb.RelayEnvelope_Row{Row: row}})
				},
			})
			client, closeClient := writeTestClient(address, writeClientInput{socket: "/runtime/demo/agent.sock"})
			defer closeClient()
			err := client.Relay(
				context.Background(),
				host.Host("dev"),
				"panemux",
				func(context.Context, relay.HistoryRow) (string, error) {
					return relay.OutcomeDelivered, nil
				},
			)
			require.ErrorContains(t, err, test.want)
		})
	}
}

func TestClientRosterRoundTripAndUnavailableAgent(t *testing.T) {
	server := NewServer(ServerOptions{
		Members:  func(context.Context, string) ([]string, error) { return []string{"alice"}, nil },
		Interval: time.Hour,
	})
	address, shutdown := serveGRPCTestServer(t, server)
	defer shutdown()
	client, closeClient := writeTestClient(address, writeClientInput{socket: "/runtime/demo/agent.sock"})
	defer closeClient()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	members, err := client.Roster(ctx, host.Host("dev"), "panemux")
	require.NoError(t, err)
	assert.Equal(t, []string{"alice"}, members)

	missingClient, closeMissing := writeTestClient(address, writeClientInput{missing: true})
	defer closeMissing()
	_, err = missingClient.Roster(ctx, host.Host("dev"), "panemux")
	require.ErrorIs(t, err, ErrWriterUnavailable)
}

func TestRelayTransportRejectsEmptyRowIDBeforeSend(t *testing.T) {
	transport := newRelayStreamTransport(nil)
	_, err := transport.Deliver(context.Background(), relay.OutgoingRow{Seq: 1})
	require.ErrorContains(t, err, "row ID is empty")
}

type fakeRelayStream struct {
	ctx       context.Context
	recvErr   error
	recvFunc  func() (*hostagentpb.RelayEnvelope, error)
	sendErr   error
	recvQueue []*hostagentpb.RelayEnvelope
	sent      []*hostagentpb.RelayEnvelope
	mu        sync.Mutex
}

func newFakeRelayStream(ctx context.Context) *fakeRelayStream {
	if ctx == nil {
		ctx = context.Background()
	}
	return &fakeRelayStream{ctx: ctx}
}

func (s *fakeRelayStream) Recv() (*hostagentpb.RelayEnvelope, error) {
	if s.recvFunc != nil {
		return s.recvFunc()
	}
	s.mu.Lock()
	if len(s.recvQueue) != 0 {
		envelope := s.recvQueue[0]
		s.recvQueue = s.recvQueue[1:]
		s.mu.Unlock()
		return envelope, nil
	}
	err := s.recvErr
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	<-s.ctx.Done()
	return nil, s.ctx.Err()
}

func (s *fakeRelayStream) Send(envelope *hostagentpb.RelayEnvelope) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, envelope)
	return s.sendErr
}

func (s *fakeRelayStream) Context() context.Context     { return s.ctx }
func (s *fakeRelayStream) SetHeader(metadata.MD) error  { return nil }
func (s *fakeRelayStream) SendHeader(metadata.MD) error { return nil }
func (s *fakeRelayStream) SetTrailer(metadata.MD)       {}
func (s *fakeRelayStream) Header() (metadata.MD, error) { return metadata.MD{}, nil }
func (s *fakeRelayStream) Trailer() metadata.MD         { return metadata.MD{} }
func (s *fakeRelayStream) CloseSend() error             { return nil }
func (s *fakeRelayStream) SendMsg(any) error            { return errors.New("unexpected send message") }
func (s *fakeRelayStream) RecvMsg(any) error            { return errors.New("unexpected receive message") }

func relayOpenEnvelope(team string) *hostagentpb.RelayEnvelope {
	return &hostagentpb.RelayEnvelope{Kind: &hostagentpb.RelayEnvelope_Open{Open: &hostagentpb.RelayOpen{
		Protocol: Protocol, Team: team,
	}}}
}

func TestRelayRowToProtoRejectsInvalidTimestamp(t *testing.T) {
	row := relayTestRow()
	row.Row.At = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	_, err := relayRowToProto(row)
	require.ErrorContains(t, err, "relay row timestamp")
}

func TestRelayTransportDeliverPropagatesSendReceiveAndContextFailures(t *testing.T) {
	t.Run("send", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		stream.sendErr = errors.New("send unavailable")
		transport := newRelayStreamTransport(stream)
		_, err := transport.Deliver(context.Background(), relayTestRow())
		require.ErrorContains(t, err, "send relay row")
	})
	t.Run("receive", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		transport := newRelayStreamTransport(stream)
		receiveErr := errors.New("ack receive unavailable")
		transport.fail(receiveErr)
		_, err := transport.Deliver(context.Background(), relayTestRow())
		require.ErrorIs(t, err, receiveErr)
	})
	t.Run("context", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		transport := newRelayStreamTransport(stream)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := transport.Deliver(ctx, relayTestRow())
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestRelayTransportReceiveAcksRejectsStreamFailureAndNonAck(t *testing.T) {
	t.Run("receive failure", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		stream.recvErr = errors.New("stream closed")
		transport := newRelayStreamTransport(stream)
		transport.receiveAcks()
		require.ErrorContains(t, <-transport.recvErr, "stream closed")
	})
	t.Run("non-ack envelope", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		stream.recvQueue = append(stream.recvQueue, relayOpenEnvelope("panemux"))
		transport := newRelayStreamTransport(stream)
		transport.receiveAcks()
		require.ErrorContains(t, <-transport.recvErr, "expected ack envelope")
	})
	t.Run("context done while ack channel is full", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		stream := newFakeRelayStream(ctx)
		stream.recvQueue = append(stream.recvQueue, &hostagentpb.RelayEnvelope{
			Kind: &hostagentpb.RelayEnvelope_Ack{Ack: &hostagentpb.RelayAck{Seq: 1, RowId: "row-1"}},
		})
		transport := newRelayStreamTransport(stream)
		transport.acks <- relay.Ack{Seq: 1, RowID: "occupied"}
		cancel()
		transport.receiveAcks()
	})
}

func relayServiceForTest(opts ServerOptions) *hostAgentService {
	return &hostAgentService{server: NewServer(opts)}
}

func TestRelayServerRejectsUnavailableAndMalformedOpen(t *testing.T) {
	t.Run("unimplemented", func(t *testing.T) {
		err := relayServiceForTest(ServerOptions{}).Relay(nil)
		require.Equal(t, codes.Unimplemented, status.Code(err), err)
	})
	t.Run("receive open failure", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		stream.recvErr = errors.New("stream unavailable")
		service := relayServiceForTest(ServerOptions{
			StartRelay: func(context.Context, string, relay.RelayTransport) (RelaySession, error) {
				return relaySessionFunc(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }), nil
			},
		})
		err := service.Relay(stream)
		require.ErrorContains(t, err, "receive relay open")
	})
	t.Run("protocol mismatch", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		open := relayOpenEnvelope("panemux")
		open.GetOpen().Protocol = Protocol + 1
		stream.recvQueue = append(stream.recvQueue, open)
		service := relayServiceForTest(ServerOptions{
			StartRelay: func(context.Context, string, relay.RelayTransport) (RelaySession, error) {
				return relaySessionFunc(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }), nil
			},
		})
		err := service.Relay(stream)
		require.Equal(t, codes.InvalidArgument, status.Code(err), err)
		require.ErrorContains(t, err, "protocol mismatch")
	})
	t.Run("invalid team", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		stream.recvQueue = append(stream.recvQueue, relayOpenEnvelope("bad/team"))
		service := relayServiceForTest(ServerOptions{
			StartRelay: func(context.Context, string, relay.RelayTransport) (RelaySession, error) {
				return relaySessionFunc(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }), nil
			},
		})
		err := service.Relay(stream)
		require.Equal(t, codes.InvalidArgument, status.Code(err), err)
	})
}

func TestRelayServerPropagatesReadyFactoryAndPublisherFailures(t *testing.T) {
	readySession := func(context.Context, string, relay.RelayTransport) (RelaySession, error) {
		return relaySessionFunc(func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }), nil
	}
	t.Run("send ready", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stream := newFakeRelayStream(ctx)
		stream.recvQueue = append(stream.recvQueue, relayOpenEnvelope("panemux"))
		stream.sendErr = errors.New("send unavailable")
		service := relayServiceForTest(ServerOptions{StartRelay: readySession})
		err := service.Relay(stream)
		require.ErrorContains(t, err, "send relay ready")
	})
	t.Run("factory", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stream := newFakeRelayStream(ctx)
		stream.recvQueue = append(stream.recvQueue, relayOpenEnvelope("panemux"))
		service := relayServiceForTest(ServerOptions{
			StartRelay: func(context.Context, string, relay.RelayTransport) (RelaySession, error) {
				return nil, errors.New("publisher unavailable")
			},
		})
		err := service.Relay(stream)
		require.Equal(t, codes.Unavailable, status.Code(err), err)
		require.ErrorContains(t, err, "publisher unavailable")
	})
	t.Run("publisher run", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		stream := newFakeRelayStream(ctx)
		stream.recvQueue = append(stream.recvQueue, relayOpenEnvelope("panemux"))
		service := relayServiceForTest(ServerOptions{
			StartRelay: func(context.Context, string, relay.RelayTransport) (RelaySession, error) {
				return relaySessionFunc(func(context.Context) error { return errors.New("publish failed") }), nil
			},
		})
		err := service.Relay(stream)
		require.ErrorContains(t, err, "relay publisher")
	})
}

func TestRosterReportsUnavailableMemberRead(t *testing.T) {
	t.Run("unimplemented", func(t *testing.T) {
		_, err := relayServiceForTest(ServerOptions{}).Roster(
			context.Background(), &hostagentpb.RosterRequest{Team: "panemux"},
		)
		require.Equal(t, codes.Unimplemented, status.Code(err), err)
	})
	t.Run("members failure", func(t *testing.T) {
		service := relayServiceForTest(ServerOptions{
			Members: func(context.Context, string) ([]string, error) { return nil, errors.New("roster unavailable") },
		})
		_, err := service.Roster(context.Background(), &hostagentpb.RosterRequest{Team: "panemux"})
		require.Equal(t, codes.Unavailable, status.Code(err), err)
		require.ErrorContains(t, err, "roster unavailable")
	})
}

func TestHistoryRowFromProtoRejectsInvalidTimestamp(t *testing.T) {
	row := relayTestRow().Row
	_, err := historyRowFromProto(&hostagentpb.RelayRow{
		Seq: 1, RowId: row.ID, Team: row.Team, From: row.From, To: row.To, Body: row.Body,
		At: timestamppb.New(time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)),
	})
	require.ErrorContains(t, err, "relay row timestamp")
}

func relayProtoRowEnvelope(seq uint64, team string) *hostagentpb.RelayEnvelope {
	row := relayTestRow().Row
	row.Team = team
	return &hostagentpb.RelayEnvelope{Kind: &hostagentpb.RelayEnvelope_Row{Row: &hostagentpb.RelayRow{
		Seq: seq, RowId: row.ID, Team: row.Team, From: row.From, To: row.To, Body: row.Body,
		At: timestamppb.New(row.At),
	}}}
}

func TestReceiveRelayRowsRejectsMalformedInputAndAckFailure(t *testing.T) {
	handler := func(context.Context, relay.HistoryRow) (string, error) { return "", nil }
	t.Run("non-row envelope", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		stream.recvQueue = append(stream.recvQueue, relayOpenEnvelope("panemux"))
		err := receiveRelayRows(context.Background(), stream, "panemux", handler)
		require.ErrorContains(t, err, "expected row envelope")
	})
	t.Run("handler failure", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		stream.recvQueue = append(stream.recvQueue, relayProtoRowEnvelope(1, "panemux"))
		handlerErr := func(context.Context, relay.HistoryRow) (string, error) {
			return "", errors.New("handler unavailable")
		}
		err := receiveRelayRows(context.Background(), stream, "panemux", handlerErr)
		require.ErrorContains(t, err, "handle relay row")
	})
	t.Run("ack send failure", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		stream.recvQueue = append(stream.recvQueue, relayProtoRowEnvelope(1, "panemux"))
		stream.sendErr = errors.New("ack unavailable")
		err := receiveRelayRows(context.Background(), stream, "panemux", handler)
		require.ErrorContains(t, err, "send relay ack")
	})
	t.Run("receive failure", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		stream.recvErr = errors.New("row receive unavailable")
		err := receiveRelayRows(context.Background(), stream, "panemux", handler)
		require.ErrorContains(t, err, "receive relay row")
	})
}

func TestAwaitRelayReadyRejectsFailureWrongEnvelopeTimeoutAndStreamEnd(t *testing.T) {
	t.Run("receive failure", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		stream.recvErr = errors.New("ready receive unavailable")
		err := awaitRelayReady(stream, func() {})
		require.ErrorContains(t, err, "receive relay ready")
	})
	t.Run("wrong envelope", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		stream.recvQueue = append(stream.recvQueue, &hostagentpb.RelayEnvelope{
			Kind: &hostagentpb.RelayEnvelope_Ack{Ack: &hostagentpb.RelayAck{Seq: 1, RowId: "row-1"}},
		})
		err := awaitRelayReady(stream, func() {})
		require.ErrorContains(t, err, "expected ready envelope")
	})
	t.Run("timeout", func(t *testing.T) {
		release := make(chan struct{})
		stream := newFakeRelayStream(context.Background())
		stream.recvFunc = func() (*hostagentpb.RelayEnvelope, error) {
			<-release
			return nil, errors.New("released")
		}
		started := time.Now()
		err := awaitRelayReady(stream, func() { close(release) })
		require.ErrorContains(t, err, "receive relay ready: timeout")
		require.GreaterOrEqual(t, time.Since(started), relayOpenTimeout)
	})
	t.Run("stream context", func(t *testing.T) {
		ctx, cancelStream := context.WithCancel(context.Background())
		release := make(chan struct{})
		stream := newFakeRelayStream(ctx)
		stream.recvFunc = func() (*hostagentpb.RelayEnvelope, error) {
			<-release
			return nil, errors.New("released")
		}
		cancelStream()
		err := awaitRelayReady(stream, func() { close(release) })
		require.ErrorIs(t, err, context.Canceled)
	})
}

func relaySeededClient(t *testing.T, rpc hostagentpb.HostAgentClient) *Client {
	t.Helper()
	client := NewClient(fixedStartTool(), func(context.Context, host.Host, string) (net.Conn, error) {
		return nil, errors.New("unexpected dial")
	})
	client.connections[host.Host("dev")] = unitHostConnection(t, rpc)
	t.Cleanup(client.Close)
	return client
}

func TestClientRelayRejectsInvalidInputAndEarlyStreamFailures(t *testing.T) {
	handler := func(context.Context, relay.HistoryRow) (string, error) { return "", nil }
	t.Run("validation", func(t *testing.T) {
		client := NewClient(fixedStartTool(), func(context.Context, host.Host, string) (net.Conn, error) {
			return nil, errors.New("unexpected dial")
		})
		defer client.Close()
		err := client.Relay(context.Background(), host.Host("dev"), "panemux", nil)
		require.ErrorContains(t, err, "relay row handler is required")
		err = client.Relay(context.Background(), host.Host("dev"), "bad/team", handler)
		require.ErrorIs(t, err, relay.ErrInvalidWrite)
	})
	t.Run("start failure", func(t *testing.T) {
		tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
			return nil, errors.New("agent control unavailable")
		}), Source{})
		client := NewClient(tool, func(context.Context, host.Host, string) (net.Conn, error) {
			return nil, errors.New("unexpected dial")
		})
		defer client.Close()
		err := client.Relay(context.Background(), host.Host("dev"), "panemux", handler)
		require.ErrorContains(t, err, "agent control unavailable")
	})
	t.Run("connection failure", func(t *testing.T) {
		client := NewClient(fixedStartTool(), func(context.Context, host.Host, string) (net.Conn, error) {
			return nil, errors.New("agent socket unavailable")
		})
		defer client.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		err := client.Relay(ctx, host.Host("dev"), "panemux", handler)
		require.ErrorContains(t, err, "agent streamlocal")
	})
	t.Run("open stream failure", func(t *testing.T) {
		client := relaySeededClient(t, hostAgentClientHandlers{
			relay: func(context.Context, ...grpc.CallOption) (hostagentpb.HostAgent_RelayClient, error) {
				return nil, errors.New("relay stream unavailable")
			},
		})
		err := client.Relay(context.Background(), host.Host("dev"), "panemux", handler)
		require.ErrorContains(t, err, "open relay stream")
	})
	t.Run("open send failure", func(t *testing.T) {
		stream := newFakeRelayStream(context.Background())
		stream.sendErr = errors.New("open send unavailable")
		client := relaySeededClient(t, hostAgentClientHandlers{
			relay: func(context.Context, ...grpc.CallOption) (hostagentpb.HostAgent_RelayClient, error) {
				return stream, nil
			},
		})
		err := client.Relay(context.Background(), host.Host("dev"), "panemux", handler)
		require.ErrorContains(t, err, "send relay open")
	})
}

func TestClientRosterRejectsInvalidInputAndPropagatesFailures(t *testing.T) {
	t.Run("invalid team", func(t *testing.T) {
		client := NewClient(fixedStartTool(), func(context.Context, host.Host, string) (net.Conn, error) {
			return nil, errors.New("unexpected dial")
		})
		defer client.Close()
		_, err := client.Roster(context.Background(), host.Host("dev"), "bad/team")
		require.ErrorIs(t, err, relay.ErrInvalidWrite)
	})
	t.Run("connection failure", func(t *testing.T) {
		client := NewClient(fixedStartTool(), func(context.Context, host.Host, string) (net.Conn, error) {
			return nil, errors.New("agent socket unavailable")
		})
		defer client.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		_, err := client.Roster(ctx, host.Host("dev"), "panemux")
		require.ErrorContains(t, err, "agent streamlocal")
	})
	t.Run("unimplemented", func(t *testing.T) {
		client := relaySeededClient(t, hostAgentClientHandlers{
			roster: func(context.Context, *hostagentpb.RosterRequest, ...grpc.CallOption) (*hostagentpb.RosterResponse, error) {
				return nil, status.Error(codes.Unimplemented, "unknown method")
			},
		})
		_, err := client.Roster(context.Background(), host.Host("dev"), "panemux")
		require.ErrorIs(t, err, ErrWriterUnavailable)
	})
	t.Run("rpc failure", func(t *testing.T) {
		client := relaySeededClient(t, hostAgentClientHandlers{
			roster: func(context.Context, *hostagentpb.RosterRequest, ...grpc.CallOption) (*hostagentpb.RosterResponse, error) {
				return nil, errors.New("roster rpc unavailable")
			},
		})
		_, err := client.Roster(context.Background(), host.Host("dev"), "panemux")
		require.ErrorContains(t, err, "roster rpc unavailable")
		require.NotErrorIs(t, err, ErrWriterUnavailable)
	})
}
