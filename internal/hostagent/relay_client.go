package hostagent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"panemux/internal/host"
	"panemux/internal/hostagent/hostagentpb"
	"panemux/internal/ports"
	"panemux/internal/relay"
)

// RelayRowHandler is panemux's synchronous router entry for one row received
// on a relay stream. A nil error means the row is terminal and may be acked;
// outcome is diagnostic text carried back to the publisher's host.
type RelayRowHandler func(ctx context.Context, row relay.HistoryRow) (outcome string, err error)

// Roster reads one host's agmsg roster through its agent. It reuses the
// shared host connection and applies the same narrow RPC timeout as writes.
func (c *Client) Roster(ctx context.Context, h host.Host, team string) ([]string, error) {
	if err := relay.ValidateIdentifier("team", team); err != nil {
		return nil, err //nolint:wrapcheck // transparent shared validation contract
	}
	startCtx, cancel := context.WithTimeout(ctx, connectionTimeout)
	path, err := c.tool.start(startCtx, h)
	cancel()
	if err != nil {
		return nil, classifyWriteStartError(fmt.Errorf("start host agent for relay roster: %w", err))
	}
	conn, err := c.connectionFor(ctx, h, path)
	if err != nil {
		return nil, classifyWriteStartError(err)
	}
	defer conn.release()
	rosterCtx, cancelRoster := context.WithTimeout(ctx, RPCTimeout)
	response, err := conn.rpc.Roster(rosterCtx, &hostagentpb.RosterRequest{Team: team})
	cancelRoster()
	if err != nil {
		if status.Code(err) == codes.Unimplemented {
			return nil, fmt.Errorf("%w: %s", ErrWriterUnavailable, status.Convert(err).Message())
		}
		return nil, fmt.Errorf("read relay roster through host agent: %w", err)
	}
	return response.GetMembers(), nil
}

// Relay connects one relay stream, validates its session progression, feeds
// every row to handler synchronously, and sends an ack only after handler
// reports the row terminal. Any protocol violation closes the stream without
// ack so the publisher reconnects and retries the same row.
func (c *Client) Relay(ctx context.Context, h host.Host, team string, handler RelayRowHandler) error {
	if handler == nil {
		return errors.New("relay row handler is required")
	}
	if err := relay.ValidateIdentifier("team", team); err != nil {
		return err //nolint:wrapcheck // transparent shared validation contract
	}
	startCtx, cancelStart := context.WithTimeout(ctx, connectionTimeout)
	path, err := c.tool.start(startCtx, h)
	cancelStart()
	if err != nil {
		return classifyWriteStartError(fmt.Errorf("start host agent for relay stream: %w", err))
	}
	conn, err := c.connectionFor(ctx, h, path)
	if err != nil {
		return classifyWriteStartError(err)
	}
	defer conn.release()
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	stream, err := conn.rpc.Relay(streamCtx)
	if err != nil {
		return fmt.Errorf("open relay stream: %w", err)
	}
	stream = measureRelayStream(stream, h, c.diagnostics)
	if err := stream.Send(&hostagentpb.RelayEnvelope{Kind: &hostagentpb.RelayEnvelope_Open{Open: &hostagentpb.RelayOpen{
		Protocol: conn.agentProtocol, Team: team,
	}}}); err != nil {
		return fmt.Errorf("send relay open: %w", err)
	}
	if err := awaitRelayReady(stream, cancelStream); err != nil {
		return err
	}
	return receiveRelayRows(ctx, stream, team, handler)
}

type measuredRelayStream struct {
	hostagentpb.HostAgent_RelayClient
	recorder ports.DiagnosticsRecorder
	host     string
}

// measureRelayStream times every synchronous relay-frame send. Only the
// encoded size is retained; row bodies and identifiers never enter diagnostics.
func measureRelayStream(
	stream hostagentpb.HostAgent_RelayClient, h host.Host, recorder ports.DiagnosticsRecorder,
) hostagentpb.HostAgent_RelayClient {
	if recorder == nil {
		return stream
	}
	return measuredRelayStream{HostAgent_RelayClient: stream, recorder: recorder, host: string(h)}
}

func (s measuredRelayStream) Send(envelope *hostagentpb.RelayEnvelope) error {
	started := time.Now()
	err := s.HostAgent_RelayClient.Send(envelope)
	s.recorder.RecordTraffic(s.host, ports.DiagnosticMessage, proto.Size(envelope), time.Since(started))
	return err //nolint:wrapcheck // transparent measurement wrapper around the stream send
}

func (s measuredRelayStream) Recv() (*hostagentpb.RelayEnvelope, error) {
	envelope, err := s.HostAgent_RelayClient.Recv()
	if err == nil {
		s.recorder.RecordTraffic(s.host, ports.DiagnosticMessage, proto.Size(envelope), ports.DiagnosticBlockedUnmeasured)
	}
	return envelope, err //nolint:wrapcheck // transparent measurement wrapper around the stream receive
}

func receiveRelayRows(
	ctx context.Context,
	stream hostagentpb.HostAgent_RelayClient,
	team string,
	handler RelayRowHandler,
) error {
	var expected uint64 = 1
	for {
		envelope, err := stream.Recv()
		if err != nil {
			return fmt.Errorf("receive relay row: %w", err)
		}
		rowProto := envelope.GetRow()
		if rowProto == nil {
			return errors.New("relay protocol violation: expected row envelope")
		}
		if rowProto.GetSeq() != expected {
			return fmt.Errorf("relay protocol violation: row sequence jumped from %d to %d", expected, rowProto.GetSeq())
		}
		row, err := historyRowFromProto(rowProto)
		if err != nil {
			return fmt.Errorf("relay protocol violation: %w", err)
		}
		if row.Team != team {
			return fmt.Errorf("relay protocol violation: row team %q does not match stream team %q", row.Team, team)
		}
		outcome, err := handler(ctx, row)
		if err != nil {
			return fmt.Errorf("handle relay row %q: %w", row.ID, err)
		}
		if err := stream.Send(&hostagentpb.RelayEnvelope{Kind: &hostagentpb.RelayEnvelope_Ack{Ack: &hostagentpb.RelayAck{
			Seq: rowProto.GetSeq(), RowId: row.ID, Outcome: outcome,
		}}}); err != nil {
			return fmt.Errorf("send relay ack for row %q: %w", row.ID, err)
		}
		expected++
	}
}

func awaitRelayReady(stream hostagentpb.HostAgent_RelayClient, cancel context.CancelFunc) error {
	type result struct {
		envelope *hostagentpb.RelayEnvelope
		err      error
	}
	received := make(chan result, 1)
	go func() {
		envelope, err := stream.Recv()
		received <- result{envelope: envelope, err: err}
	}()
	timer := time.NewTimer(relayOpenTimeout)
	defer timer.Stop()
	select {
	case outcome := <-received:
		if outcome.err != nil {
			return fmt.Errorf("receive relay ready: %w", outcome.err)
		}
		if outcome.envelope.GetReady() == nil {
			return errors.New("relay protocol violation: expected ready envelope")
		}
		return nil
	case <-timer.C:
		cancel()
		return errors.New("receive relay ready: timeout")
	case <-stream.Context().Done():
		return fmt.Errorf("receive relay ready: %w", stream.Context().Err())
	}
}
