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
// host-local cursors; implementations return rows in source order after afterID.
// A missing cursor may replay the bounded window. Since reports an expected
// unavailable transport with ErrMessagesUnavailable rather than as an empty
// successful read. Sends support identities that are not members of the
// destination host's roster.
type MessageClient interface {
	HostID() string
	Send(ctx context.Context, team, from, to, body string) error
	Since(ctx context.Context, team, afterID string, limit int) ([]Row, error)
}
