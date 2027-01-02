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

// ErrWriterUnavailable means the destination host's agent can never accept
// this write as things stand: the agent is missing, stopped, protocol
// incompatible, or too old to carry the write RPC. It is the FR5 permanent
// non-delivery condition — the delivery must fail immediately rather than
// falling back to any other write path, because a second write path would
// escape the sink's duplicate suppression.
var ErrWriterUnavailable = errors.New("host agent cannot accept relay operations")

// writeRPCTimeout bounds one write call. A write can wait on the destination
// agmsg store briefly, but a wedged store must not pin the relay's per-host
// operation budget forever.
const writeRPCTimeout = RPCTimeout

func relayWriteToProto(write relay.Write) *hostagentpb.RelayWriteRequest {
	return &hostagentpb.RelayWriteRequest{
		SourceHost: write.Source.Host, SourceTeam: write.Source.Team, SourceRowId: write.Source.RowID,
		Team: write.Team, From: write.From, To: write.To, Body: write.Body,
	}
}

func classifyWriteStartError(err error) error {
	switch {
	case errors.Is(err, ErrMissing), errors.Is(err, ErrProtocol), errors.Is(err, ErrStopped):
		return fmt.Errorf("%w: %w", ErrWriterUnavailable, err)
	default:
		return err
	}
}

func classifyWriteRPCError(err error) error {
	if err == nil {
		return nil
	}
	switch status.Code(err) {
	case codes.InvalidArgument:
		return fmt.Errorf("%w: %s", relay.ErrInvalidWrite, status.Convert(err).Message())
	case codes.Unimplemented:
		return fmt.Errorf("%w: %s", ErrWriterUnavailable, status.Convert(err).Message())
	default:
		return fmt.Errorf("write board message through host agent: %w", err)
	}
}

// WriteMessage delivers one relay write to the host's agent. The write
// reuses the host's shared observation connection rather than opening a
// second SSH channel. Errors classify into three kinds: invalid input
// (relay.ErrInvalidWrite, never retryable), an unavailable writer
// (ErrWriterUnavailable, the FR5 immediate non-delivery condition), and
// ordinary transient failures (everything else).
func (c *Client) WriteMessage(ctx context.Context, h host.Host, write relay.Write) error {
	if err := relay.ValidateWrite(write); err != nil {
		return err //nolint:wrapcheck // transparent shared validation contract
	}
	startCtx, cancel := context.WithTimeout(ctx, connectionTimeout)
	path, err := c.tool.start(startCtx, h)
	cancel()
	if err != nil {
		return classifyWriteStartError(fmt.Errorf("start host agent for board write: %w", err))
	}
	conn, err := c.connectionFor(ctx, h, path)
	if err != nil {
		return classifyWriteStartError(err)
	}
	defer conn.release()
	writeCtx, cancelWrite := context.WithTimeout(ctx, writeRPCTimeout)
	request := relayWriteToProto(write)
	started := time.Now()
	_, err = conn.rpc.WriteRelayMessage(writeCtx, request)
	cancelWrite()
	if c.diagnostics != nil {
		c.diagnostics.RecordTraffic(string(h), ports.DiagnosticMessage, proto.Size(request), time.Since(started))
	}
	return classifyWriteRPCError(err)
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
