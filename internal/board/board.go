// Package board implements Agent Board's cross-host messaging relay through
// consumer-owned messaging ports. See docs/backend/agent-board/index.md for
// the design this package implements.
package board

import (
	"context"
	"errors"
	"time"
)

// SystemID is the reserved message transport identity used for messages that
// are terminal for relay purposes. It is deliberately not derived from the
// product name so a future rename of the application would not need to change
// it. internal/config independently rejects this same literal as a pane ID
// (see its own reservedSystemID); the two are kept in sync by convention since
// internal/board must not import internal/config.
const SystemID = "_system"

// ErrMessagesUnavailable means the transport itself is currently unavailable
// in an expected way (for example agmsg is confirmed absent). It is not a
// successful empty read: callers must not consume cold-start/backfill state or
// treat it as a transport failure that needs retry noise.
var ErrMessagesUnavailable = errors.New("message transport unavailable")

// ErrUnsupportedMessage means the transport can never write this message as
// given (for example a body containing NUL). Unlike reachability errors it is
// permanent, so the relay must not retry the same bytes forever.
var ErrUnsupportedMessage = errors.New("unsupported message")

// ErrMessageWriterMissing means the destination has no resident writer that can
// accept an acknowledged board write. It is a destination-shape error, not a
// reachability error: the relay notifies the sender immediately instead of
// retrying a host panemux cannot write through.
var ErrMessageWriterMissing = errors.New("panemux-agent is not installed")

// MessageWriteID names the source-stream row a board write carries. RowID is
// opaque and equality-only, exactly like MessageClient's cursor IDs.
type MessageWriteID struct {
	SourceEndpoint string
	Team           string
	RowID          string
}

// MessageWrite is one acknowledged cross-host write. Team is repeated outside
// the ID because the ID names the source stream position while the remaining
// fields are the destination write tuple.
type MessageWrite struct {
	ID   MessageWriteID
	Team string
	From string
	To   string
	Body string
}

// MessageWriter is the optional acknowledged-write port implemented by
// transports that can suppress duplicates. Transports without it keep the
// legacy best-effort Send behavior.
type MessageWriter interface {
	WriteMessage(ctx context.Context, write MessageWrite) error
}

// Row is a single host message transported on one host.
type Row struct {
	At   time.Time
	ID   string // message transport's own id, host-scoped — NOT globally unique, NOT assumed numeric
	Host string // which MessageClient/host this row came from
	Team string
	From string
	To   string
	Body string
}

// MessageClient is the message transport required by the relay. IDs are opaque,
// host-local cursors. MessagesBefore returns one newest-first-selection page in
// source order: the newest rows before beforeID, or the newest page when beforeID
// is empty. It is a page primitive, not a loss boundary; relay pagination decides
// how far back to read. Since is the transport's compatibility newest-window read
// for non-relay callers. Both report an expected unavailable transport with
// ErrMessagesUnavailable rather than as an empty successful read.
type MessageClient interface {
	HostID() string
	Send(ctx context.Context, team, from, to, body string) error
	Since(ctx context.Context, team, afterID string, limit int) ([]Row, error)
	MessagesBefore(ctx context.Context, team, beforeID string, limit int) ([]Row, error)
}

// MessageMemberLister is the optional roster read a transport can expose. The
// relay uses it to distinguish an incorrect recipient name from an unreachable
// destination; transports without it keep the pre-roster-check behavior.
type MessageMemberLister interface {
	Members(ctx context.Context, team string) ([]string, error)
}
