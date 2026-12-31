package relay

import "context"

// InProcessTransport connects a Publisher in the panemux server process to
// that process's Router without a network stream. It preserves the same
// synchronous row/ack contract as the gRPC transport.
type InProcessTransport struct {
	Router     *Router
	SourceHost string
}

func (t InProcessTransport) Deliver(ctx context.Context, row OutgoingRow) (Ack, error) {
	outcome, err := t.Router.HandleRow(ctx, t.SourceHost, row.Row)
	if err != nil {
		return Ack{}, err //nolint:wrapcheck // transparent in-process transport seam
	}
	return Ack{Seq: row.Seq, RowID: row.Row.ID, Outcome: outcome}, nil
}
