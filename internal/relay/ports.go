package relay

import (
	"context"
	"errors"
)

// OutboxReader is the publisher-side agmsg read port. Messages pages backward
// in source order; Members returns the unqualified agmsg roster names for one
// team on the host that owns the outbox.
type OutboxReader interface {
	Messages(ctx context.Context, team, beforeID string, limit int) ([]HistoryRow, error)
	Members(ctx context.Context, team string) ([]string, error)
}

// OutboxWriter is the publisher-side port used for recovery notices.
type OutboxWriter interface {
	Send(ctx context.Context, team, from, to, body string) error
}

// OutgoingRow is one outbox row and its position in one relay-stream session.
// Seq is stream-scoped: a reconnect starts a new session and numbering begins
// again, while RowID remains the durable outbox identity.
type OutgoingRow struct {
	Seq uint64
	Row HistoryRow
}

// Ack is the router's terminal receipt for one row. Outcome is diagnostic
// text for logs and status surfaces; it does not change cursor advancement.
type Ack struct {
	Seq     uint64
	RowID   string
	Outcome string
}

// RelayTransport carries one row to the router and waits for its ack. The
// publisher deliberately performs this as one synchronous operation so at
// most one row is unacknowledged.
type RelayTransport interface {
	Deliver(ctx context.Context, row OutgoingRow) (Ack, error)
}

// DestinationLink is one destination host's write and roster surface.
type DestinationLink interface {
	Write(ctx context.Context, write Write) error
	Members(ctx context.Context, team string) ([]string, error)
}

// ErrDestinationUnavailable is the permanent destination condition: no agent,
// an incompatible protocol, or an agent too old to carry the relay RPCs. The
// router treats it as immediate non-delivery rather than retrying it.
var ErrDestinationUnavailable = errors.New("relay destination unavailable")
