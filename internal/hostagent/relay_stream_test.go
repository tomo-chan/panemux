package hostagent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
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

func TestRelayStreamRoundTripCarriesRowAndAck(t *testing.T) {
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
	address, shutdown := serveGRPCTestServer(t, server)
	defer shutdown()
	client, closeClient := writeTestClient(address, writeClientInput{socket: "/runtime/demo/agent.sock"})
	defer closeClient()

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
