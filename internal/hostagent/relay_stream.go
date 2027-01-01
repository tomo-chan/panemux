package hostagent

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	"panemux/internal/hostagent/hostagentpb"
	"panemux/internal/relay"
)

// RelaySession is the publisher loop one relay stream owns.
type RelaySession interface {
	Run(ctx context.Context) error
}

// RelaySessionFactory composes a publisher for one validated relay-stream
// team. The transport is stream-owned and must not be retained after Run ends.
type RelaySessionFactory func(ctx context.Context, team string, transport relay.RelayTransport) (RelaySession, error)

type relayStreamTransport struct {
	stream  hostagentpb.HostAgent_RelayServer
	acks    chan relay.Ack
	recvErr chan error
	sendMu  sync.Mutex
	failMu  sync.Mutex
	failed  bool
}

func newRelayStreamTransport(stream hostagentpb.HostAgent_RelayServer) *relayStreamTransport {
	return &relayStreamTransport{stream: stream, acks: make(chan relay.Ack, 1), recvErr: make(chan error, 1)}
}

func relayRowToProto(row relay.OutgoingRow) (*hostagentpb.RelayEnvelope, error) {
	if row.Row.ID == "" {
		return nil, errors.New("relay row ID is empty")
	}
	at := timestamppb.New(row.Row.At)
	if err := at.CheckValid(); err != nil {
		return nil, fmt.Errorf("relay row timestamp: %w", err)
	}
	return &hostagentpb.RelayEnvelope{Kind: &hostagentpb.RelayEnvelope_Row{Row: &hostagentpb.RelayRow{
		Seq: row.Seq, RowId: row.Row.ID, Team: row.Row.Team, From: row.Row.From,
		To: row.Row.To, Body: row.Row.Body, At: at, BodyOversized: row.Row.BodyOversized,
	}}}, nil
}

func (t *relayStreamTransport) Deliver(ctx context.Context, row relay.OutgoingRow) (relay.Ack, error) {
	envelope, err := relayRowToProto(row)
	if err != nil {
		return relay.Ack{}, err
	}
	t.sendMu.Lock()
	err = t.stream.Send(envelope)
	t.sendMu.Unlock()
	if err != nil {
		return relay.Ack{}, fmt.Errorf("send relay row: %w", err)
	}
	select {
	case ack := <-t.acks:
		return ack, nil
	case err := <-t.recvErr:
		return relay.Ack{}, err
	case <-ctx.Done():
		return relay.Ack{}, fmt.Errorf("wait relay ack: %w", ctx.Err())
	}
}

func (t *relayStreamTransport) fail(err error) {
	t.failMu.Lock()
	already := t.failed
	if !already {
		t.failed = true
	}
	t.failMu.Unlock()
	if !already {
		t.recvErr <- err
	}
}

// receiveAcks owns the stream's receive side. Client protocol violations are
// transport failures: no ack is synthesized and the publisher cannot advance
// its cursor.
func (t *relayStreamTransport) receiveAcks() {
	for {
		envelope, err := t.stream.Recv()
		if err != nil {
			t.fail(fmt.Errorf("receive relay ack: %w", err))
			return
		}
		ack := envelope.GetAck()
		if ack == nil {
			t.fail(errors.New("receive relay ack: expected ack envelope"))
			return
		}
		select {
		case t.acks <- relay.Ack{Seq: ack.GetSeq(), RowID: ack.GetRowId(), Outcome: ack.GetOutcome()}:
		case <-t.stream.Context().Done():
			return
		}
	}
}

func (s *hostAgentService) registerRelaySession(team string) bool {
	s.server.mu.Lock()
	defer s.server.mu.Unlock()
	if s.server.relaySessions[team] {
		return false
	}
	s.server.relaySessions[team] = true
	return true
}

func (s *hostAgentService) unregisterRelaySession(team string) {
	s.server.mu.Lock()
	defer s.server.mu.Unlock()
	delete(s.server.relaySessions, team)
}

// Relay serves one team's outbound rows. The first client frame must be open;
// ready is sent before the publisher starts, and one team admits one active
// stream so two publishers never own the same cursor file.
func (s *hostAgentService) Relay(stream hostagentpb.HostAgent_RelayServer) error {
	if s.server.opts.StartRelay == nil {
		return statusError(codes.Unimplemented, "agent does not serve relay streams")
	}
	first, err := stream.Recv()
	if err != nil {
		return fmt.Errorf("receive relay open: %w", err)
	}
	open := first.GetOpen()
	if open == nil {
		return statusError(codes.InvalidArgument, "first relay frame must be open")
	}
	if dispositionForProtocolAt(int(open.GetProtocol()), int(s.server.currentProtocol)) != protocolGRPC {
		return statusError(codes.InvalidArgument, "relay protocol mismatch")
	}
	if validateErr := relay.ValidateIdentifier("team", open.GetTeam()); validateErr != nil {
		return statusError(codes.InvalidArgument, validateErr.Error())
	}
	team := open.GetTeam()
	if !s.registerRelaySession(team) {
		return statusError(codes.AlreadyExists, "relay team already has an active stream")
	}
	defer s.unregisterRelaySession(team)
	if sendErr := stream.Send(&hostagentpb.RelayEnvelope{
		Kind: &hostagentpb.RelayEnvelope_Ready{Ready: &hostagentpb.RelayReady{}},
	}); sendErr != nil {
		return fmt.Errorf("send relay ready: %w", sendErr)
	}
	transport := newRelayStreamTransport(stream)
	sessionCtx, cancelSession := context.WithCancel(stream.Context())
	defer cancelSession()
	session, err := s.server.opts.StartRelay(sessionCtx, team, transport)
	if err != nil {
		return statusError(codes.Unavailable, err.Error())
	}
	go transport.receiveAcks()
	if err := session.Run(sessionCtx); err != nil && stream.Context().Err() == nil {
		return fmt.Errorf("relay publisher: %w", err)
	}
	return nil
}

// Roster returns this host's unqualified agmsg roster for one validated team.
func (s *hostAgentService) Roster(
	ctx context.Context, req *hostagentpb.RosterRequest,
) (*hostagentpb.RosterResponse, error) {
	if s.server.opts.Members == nil {
		return nil, statusError(codes.Unimplemented, "agent does not serve relay rosters")
	}
	if err := relay.ValidateIdentifier("team", req.GetTeam()); err != nil {
		return nil, statusError(codes.InvalidArgument, err.Error())
	}
	members, err := s.server.opts.Members(ctx, req.GetTeam())
	if err != nil {
		return nil, statusError(codes.Unavailable, err.Error())
	}
	return &hostagentpb.RosterResponse{Members: members}, nil
}

func historyRowFromProto(row *hostagentpb.RelayRow) (relay.HistoryRow, error) {
	if row.GetTeam() == "" || row.GetRowId() == "" {
		return relay.HistoryRow{}, errors.New("relay row team and row ID must not be empty")
	}
	at, err := wireTime(row.GetAt())
	if err != nil {
		return relay.HistoryRow{}, fmt.Errorf("relay row timestamp: %w", err)
	}
	result := relay.HistoryRow{
		ID: row.GetRowId(), Team: row.GetTeam(), From: row.GetFrom(), To: row.GetTo(), Body: row.GetBody(),
		BodyOversized: row.GetBodyOversized(),
	}
	if at != nil {
		result.At = *at
	}
	return result, nil
}

// relayOpenTimeout bounds the initial open/ready handshake. Rows and acks
// inherit the caller's stream lifetime because one row can legitimately wait
// for destination recovery.
const relayOpenTimeout = RPCTimeout
