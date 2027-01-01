package relay

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	defaultRouterRetryInterval   = 5 * time.Second
	defaultRouterOperationTimout = 10 * time.Second
	routerWarningAfter           = 10 * time.Minute
	routerGiveUpAfter            = 24 * time.Hour

	// OutcomeDelivered means the destination sink accepted the row.
	OutcomeDelivered = "delivered"
	// OutcomeTerminal means the row is intentionally not relayed (local-only,
	// system, wrong team, or untrusted sender shape).
	OutcomeTerminal = "terminal"
	// OutcomeNonDelivery means the sender was notified that the row cannot or
	// did not arrive. It is still an ack: the row's delivery lifecycle is over.
	OutcomeNonDelivery = "non_delivery"
)

// DestinationDeliveryStatus is the observable backlog for one destination.
type DestinationDeliveryStatus struct {
	Pending          int
	OldestPendingFor time.Duration
}

// DeliveryStatus is Router's observability surface. It contains only rows
// currently being retried; immediately terminal rows never become backlog.
type DeliveryStatus struct {
	ByDestination map[string]DestinationDeliveryStatus
}

// RouterConfig supplies Router's live destination links and replaceable time.
type RouterConfig struct {
	Clock            Clock
	Links            func() map[string]DestinationLink
	Team             string
	RetryInterval    time.Duration
	OperationTimeout time.Duration
}

type pendingDelivery struct {
	firstFailure time.Time
	destination  string
}

// Router decides destinations and carries rows to destination sinks. It has
// no durable state: rows are owned by their source Publisher until ack, while
// retry timing and DeliveryStatus are memory-only by design.
type Router struct {
	clock            Clock
	links            func() map[string]DestinationLink
	pending          map[string]pendingDelivery
	team             string
	retryInterval    time.Duration
	operationTimeout time.Duration
	mu               sync.Mutex
}

func NewRouter(cfg RouterConfig) (*Router, error) {
	if err := ValidateIdentifier("team", cfg.Team); err != nil {
		return nil, err //nolint:wrapcheck // transparent shared validation contract
	}
	if cfg.Links == nil {
		return nil, errors.New("relay router requires destination links")
	}
	clock := cfg.Clock
	if clock == nil {
		clock = RealClock
	}
	retryInterval := cfg.RetryInterval
	if retryInterval <= 0 {
		retryInterval = defaultRouterRetryInterval
	}
	operationTimeout := cfg.OperationTimeout
	if operationTimeout <= 0 {
		operationTimeout = defaultRouterOperationTimout
	}
	return &Router{
		team: cfg.Team, links: cfg.Links, clock: clock, retryInterval: retryInterval,
		operationTimeout: operationTimeout, pending: map[string]pendingDelivery{},
	}, nil
}

// Status returns a point-in-time copy of retry backlog by destination.
func (r *Router) Status() DeliveryStatus {
	now := r.clock.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	result := DeliveryStatus{ByDestination: map[string]DestinationDeliveryStatus{}}
	for _, row := range r.pending {
		entry := result.ByDestination[row.destination]
		entry.Pending++
		//mutation:exempt[CONDITIONALS_BOUNDARY] EQUIVALENT: assigning an equal duration cannot change the maximum
		if age := now.Sub(row.firstFailure); age > entry.OldestPendingFor {
			entry.OldestPendingFor = age
		}
		result.ByDestination[row.destination] = entry
	}
	return result
}

// HandleRow carries one source row to a terminal state and returns its ack
// outcome. It is safe for concurrent use by independent source-host streams.
func (r *Router) HandleRow(ctx context.Context, sourceHost string, row HistoryRow) (string, error) {
	if terminal, reason := r.terminalRowReason(row); terminal {
		return reason, nil
	}
	if rowBodyOversized(row) {
		if err := r.writeIncorrectNoticeUntilDone(ctx, sourceHost, row, oversizedBodyNoticeReason()); err != nil {
			return "", err
		}
		return OutcomeNonDelivery, nil
	}
	name, destinationHost, malformed := parseRelayRecipient(row.To)
	if malformed != "" {
		if err := r.writeIncorrectNoticeUntilDone(ctx, sourceHost, row, malformed); err != nil {
			return "", err
		}
		return OutcomeNonDelivery, nil
	}
	return r.deliverRowWithRetries(ctx, sourceHost, row, name, destinationHost)
}

func (r *Router) deliverRowWithRetries(
	ctx context.Context,
	sourceHost string,
	row HistoryRow,
	name string,
	destinationHost string,
) (string, error) {
	key := sourceHost + "\x00" + row.ID
	var firstFailure time.Time
	warningPending := false
	warningSent := false
	defer r.clearPending(key)
	for {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("relay row %q: %w", row.ID, err)
		}
		delivered, permanent, transient := r.tryDestination(ctx, sourceHost, row, name, destinationHost)
		if delivered {
			return OutcomeDelivered, nil
		}
		if permanent != "" {
			if err := r.writeIncorrectNoticeUntilDone(ctx, sourceHost, row, permanent); err != nil {
				return "", err
			}
			return OutcomeNonDelivery, nil
		}
		//coverage:exempt tryDestination always returns delivered, a permanent reason, or a transient error
		if transient == nil {
			return "", errors.New("relay router: destination attempt produced no result")
		}
		now := r.clock.Now()
		if firstFailure.IsZero() {
			firstFailure = now
		}
		r.markPending(key, destinationHost, firstFailure)
		elapsed := now.Sub(firstFailure)
		if elapsed >= routerGiveUpAfter {
			if warningPending {
				if err := r.writeNoticeUntilDone(ctx, sourceHost, row, "warning", warningNoticeBody(row.To)); err != nil {
					return "", err
				}
			}
			if err := r.writeNoticeUntilDone(ctx, sourceHost, row, "final", finalNoticeBody(row.To)); err != nil {
				return "", err
			}
			return OutcomeNonDelivery, nil
		}
		if elapsed >= routerWarningAfter && !warningSent {
			if err := r.writeNoticeOnce(ctx, sourceHost, row, "warning", warningNoticeBody(row.To)); err == nil {
				warningSent = true
				warningPending = false
			} else {
				warningPending = true
			}
		}
		if err := r.waitRetry(ctx); err != nil {
			return "", err
		}
	}
}

func rowBodyOversized(row HistoryRow) bool {
	return row.BodyOversized || len(row.Body) > MaxBodyBytes
}

func oversizedBodyNoticeReason() string {
	return fmt.Sprintf("the message body exceeds the relay %d MiB limit", MaxBodyBytes/(1<<20))
}

func (r *Router) writeIncorrectNoticeUntilDone(
	ctx context.Context,
	sourceHost string,
	row HistoryRow,
	reason string,
) error {
	return r.writeNoticeUntilDone(ctx, sourceHost, row, "incorrect", incorrectNoticeBody(row.To, reason))
}

// terminalRowReason reports rows that are complete without forwarding. A
// qualified sender copy is especially important: accepting it as a new source
// would multiply relayed copies back into the network.
func (r *Router) terminalRowReason(row HistoryRow) (bool, string) {
	if row.Team != r.team || row.ID == "" || row.From == SystemID || row.To == SystemID ||
		strings.Contains(row.From, "@") || !ValidIdentifier(row.From) {

		return true, OutcomeTerminal
	}
	if row.BodyOversized {
		if row.Body != "" {
			return true, OutcomeTerminal
		}
	} else if len(row.Body) <= MaxBodyBytes && ValidateBody(row.Body) != nil {
		return true, OutcomeTerminal
	}
	if !strings.Contains(row.To, "@") {
		return true, OutcomeTerminal
	}
	name, _, qualified := strings.Cut(row.To, "@")
	if qualified && name == SystemID {
		return true, OutcomeTerminal
	}
	return false, ""
}

// parseRelayRecipient accepts only the relay's qualified destination shape.
// Unqualified rows are terminal before this function is called; malformed
// qualified rows instead produce sender-visible non-delivery.
func parseRelayRecipient(raw string) (name, hostID, malformed string) {
	name, hostID, qualified := strings.Cut(raw, "@")
	if !qualified || !ValidIdentifier(name) || name == SystemID || !ValidHostID(hostID) {
		return "", "", "the destination is not a valid name@host address"
	}
	return name, hostID, ""
}

func incorrectNoticeBody(destination, reason string) string {
	return fmt.Sprintf("panemux relay: your message to %q was not delivered: %s.", destination, reason)
}

func warningNoticeBody(destination string) string {
	return fmt.Sprintf("panemux relay: your message to %q has not been delivered after 10 minutes; retrying.", destination)
}

func finalNoticeBody(destination string) string {
	return fmt.Sprintf("panemux relay: your message to %q was not delivered after 24 hours; giving up.", destination)
}

func (r *Router) operationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, r.operationTimeout)
}

// tryDestination performs one destination resolution/write attempt. A nonempty
// permanent string is sender-visible incorrect destination or unavailable-agent
// non-delivery. Any other error is transient and retryable.
func (r *Router) tryDestination(
	ctx context.Context, sourceHost string, row HistoryRow, name, destinationHost string,
) (delivered bool, permanent string, transient error) {
	link, ok := r.links()[destinationHost]
	if !ok {
		return false, "the destination host is not configured", nil
	}
	membersCtx, cancelMembers := r.operationContext(ctx)
	members, err := link.Members(membersCtx, r.team)
	cancelMembers()
	if err != nil {
		if errors.Is(err, ErrDestinationUnavailable) {
			return false, "the destination host cannot accept relayed messages", nil
		}
		return false, "", fmt.Errorf("read destination roster: %w", err)
	}
	if !slices.Contains(members, name) {
		return false, "the recipient is not in the destination host roster", nil
	}
	write := Write{
		Source: Source{Host: sourceHost, Team: row.Team, RowID: row.ID},
		Team:   row.Team,
		From:   row.From + "@" + sourceHost,
		To:     name,
		Body:   row.Body,
	}
	writeCtx, cancelWrite := r.operationContext(ctx)
	err = link.Write(writeCtx, write)
	cancelWrite()
	if err == nil {
		return true, "", nil
	}
	if errors.Is(err, ErrDestinationUnavailable) {
		return false, "the destination host cannot accept relayed messages", nil
	}
	if errors.Is(err, ErrInvalidWrite) {
		return false, "the relayed write was rejected as invalid", nil
	}
	return false, "", fmt.Errorf("write destination: %w", err)
}

func (r *Router) markPending(key, destination string, firstFailure time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending[key] = pendingDelivery{destination: destination, firstFailure: firstFailure}
}

func (r *Router) clearPending(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.pending, key)
}

func (r *Router) waitRetry(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return fmt.Errorf("relay router retry wait: %w", ctx.Err())
	case <-r.clock.After(r.retryInterval):
		return nil
	}
}

func (r *Router) sourceLink(sourceHost string) (DestinationLink, error) {
	link, ok := r.links()[sourceHost]
	if !ok {
		return nil, fmt.Errorf("relay source host %q is not configured for non-delivery notice", sourceHost)
	}
	return link, nil
}

func (r *Router) writeNoticeOnce(ctx context.Context, sourceHost string, row HistoryRow, kind, body string) error {
	link, err := r.sourceLink(sourceHost)
	if err != nil {
		return err
	}
	write := Write{
		Source: Source{Host: "relay-notice", Team: row.Team, RowID: kind + ":" + row.ID},
		Team:   row.Team,
		From:   SystemID,
		To:     row.From,
		Body:   body,
	}
	writeCtx, cancel := r.operationContext(ctx)
	err = link.Write(writeCtx, write)
	cancel()
	if err != nil {
		return fmt.Errorf("write relay %s notice: %w", kind, err)
	}
	return nil
}

// writeNoticeUntilDone retries an ordinary notice-write failure because the
// original row must not be acked while its sender-visible terminal state is
// still unwritten. Invalid input is a programming/protocol failure and is not
// retried forever.
func (r *Router) writeNoticeUntilDone(ctx context.Context, sourceHost string, row HistoryRow, kind, body string) error {
	for {
		err := r.writeNoticeOnce(ctx, sourceHost, row, kind, body)
		if err == nil {
			return nil
		}
		if errors.Is(err, ErrInvalidWrite) {
			return err
		}
		if waitErr := r.waitRetry(ctx); waitErr != nil {
			return waitErr
		}
	}
}
