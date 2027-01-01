package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	defaultPublisherPageSize = 200
	defaultPublisherInterval = 5 * time.Second
	recoveryNoticeBody       = "panemux relay: the receive position for team %q on this host was unavailable " +
		"or no longer matches the message history. Relaying resumes after the newest currently visible row; " +
		"earlier messages may not have been delivered."
)

// PublisherConfig supplies the Publisher's ports. PageSize bounds one agmsg
// read, never the amount of backlog that may be delivered; Interval is the
// polling delay used by Run.
type PublisherConfig struct {
	Outbox    OutboxReader
	Writer    OutboxWriter
	Transport RelayTransport
	Store     CursorStore
	Clock     Clock
	Team      string
	PageSize  int
	Interval  time.Duration
}

// Publisher is the outbox polling publisher for one host and team. It owns
// the receive position, sends at most one unacknowledged row, and advances
// that position only after the row's terminal ack has been recorded.
type Publisher struct {
	outbox    OutboxReader
	writer    OutboxWriter
	transport RelayTransport
	store     CursorStore
	clock     Clock
	team      string
	pageSize  int
	interval  time.Duration
	seq       uint64
}

// NewPublisher stores the composition's dependencies. It performs no I/O, so
// an agent can defer state and agmsg failures until the relay session that
// actually needs them.
func NewPublisher(cfg PublisherConfig) (*Publisher, error) {
	if err := ValidateIdentifier("team", cfg.Team); err != nil {
		return nil, err //nolint:wrapcheck // transparent shared validation contract
	}
	if cfg.Outbox == nil || cfg.Writer == nil || cfg.Transport == nil || cfg.Store == nil {
		return nil, errors.New("relay publisher requires outbox, writer, transport, and cursor store")
	}
	clock := cfg.Clock
	if clock == nil {
		clock = RealClock
	}
	pageSize := cfg.PageSize
	if pageSize <= 0 {
		pageSize = defaultPublisherPageSize
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = defaultPublisherInterval
	}
	return &Publisher{
		team: cfg.Team, outbox: cfg.Outbox, writer: cfg.Writer, transport: cfg.Transport,
		store: cfg.Store, clock: clock, pageSize: pageSize, interval: interval,
	}, nil
}

// Run publishes immediately and then once every interval until ctx ends or a
// publish pass fails. A transport failure is returned so the stream owner can
// close and reconnect; the next session redelivers the unacknowledged row.
func (p *Publisher) Run(ctx context.Context) error {
	for {
		if err := p.PublishPending(ctx); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("relay publisher: %w", ctx.Err())
		case <-p.clock.After(p.interval):
		}
	}
}

// PublishPending performs one complete pass over the currently visible
// backlog after the durable cursor. Every row is terminal-acked and cursor-
// saved before the next row is sent, so a crash anywhere in that sequence can
// only re-deliver, never skip.
func (p *Publisher) PublishPending(ctx context.Context) error {
	snapshot, err := p.usableCursor(ctx)
	if err != nil {
		return err
	}
	rows, found, err := p.rowsAfterCursor(ctx, snapshot)
	if err != nil {
		return err
	}
	if !found {
		snapshot, err = p.recoverCursor(ctx)
		if err != nil {
			return err
		}
		rows, found, err = p.rowsAfterCursor(ctx, snapshot)
		if err != nil {
			return err
		}
		if !found {
			return errors.New("relay publisher: recovered cursor is absent from history")
		}
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("relay publisher: %w", err)
		}
		p.seq++
		seq := p.seq
		ack, err := p.transport.Deliver(ctx, OutgoingRow{Seq: seq, Row: rowForDelivery(row)})
		if err != nil {
			return fmt.Errorf("deliver relay row %q: %w", row.ID, err)
		}
		if ack.Seq != seq || ack.RowID != row.ID {
			return fmt.Errorf("relay publisher: mismatched ack for row %q seq %d", row.ID, seq)
		}
		if err := p.store.Save(CursorSnapshot{
			Team: p.team, RowID: row.ID, RowHash: RowFingerprint(row),
		}); err != nil {
			return fmt.Errorf("save relay outbox cursor: %w", err)
		}
	}
	return nil
}

// rowForDelivery removes a body that cannot fit inside the relay budget. The
// Router still receives the row's addressing metadata and a terminal marker,
// while the Publisher keeps the original row for fingerprinting and cursor
// advancement after the Router's ack.
func rowForDelivery(row HistoryRow) HistoryRow {
	if len(row.Body) <= MaxBodyBytes {
		return row
	}
	row.Body = ""
	row.BodyOversized = true
	return row
}

// usableCursor returns a syntactically valid cursor for this team, recovering
// first when durable state is absent, unreadable, malformed, or for another
// team. Existence and fingerprint validation require history reads and happen
// in rowsAfterCursor.
func (p *Publisher) usableCursor(ctx context.Context) (CursorSnapshot, error) {
	snapshot, present, err := p.store.Load()
	if err == nil && present && snapshot.Team == p.team && snapshot.valid() {
		return snapshot, nil
	}
	return p.recoverCursor(ctx)
}

// recoverCursor resets to the newest currently visible row. Notifications are
// fanned out before the reset is saved; when one write fails the reset remains
// unsaved and a later recovery can duplicate earlier notices, which the design
// explicitly accepts in exchange for never silently losing the notice.
func (p *Publisher) recoverCursor(ctx context.Context) (CursorSnapshot, error) {
	members, err := p.outbox.Members(ctx, p.team)
	if err != nil {
		return CursorSnapshot{}, fmt.Errorf("read relay recovery roster: %w", err)
	}
	rows, err := p.outbox.Messages(ctx, p.team, "", 1)
	if err != nil {
		return CursorSnapshot{}, fmt.Errorf("read relay recovery position: %w", err)
	}
	snapshot := CursorSnapshot{Team: p.team, EmptyHistory: true}
	if len(rows) != 0 {
		newest := rows[len(rows)-1]
		snapshot = CursorSnapshot{Team: p.team, RowID: newest.ID, RowHash: RowFingerprint(newest)}
	}
	body := fmt.Sprintf(recoveryNoticeBody, p.team)
	for _, member := range members {
		if err := p.writer.Send(ctx, p.team, SystemID, member, body); err != nil {
			return CursorSnapshot{}, fmt.Errorf("notify relay cursor recovery: %w", err)
		}
	}
	if err := p.store.Save(snapshot); err != nil {
		return CursorSnapshot{}, fmt.Errorf("save recovered relay outbox cursor: %w", err)
	}
	return snapshot, nil
}

func (p *Publisher) messagePage(ctx context.Context, beforeID string, limit int) ([]HistoryRow, error) {
	rows, err := p.outbox.Messages(ctx, p.team, beforeID, limit)
	if err != nil {
		return nil, fmt.Errorf("read relay outbox page: %w", err)
	}
	return rows, nil
}

// rowsAfterCursor reads backward by page until it finds the cursor row and
// verifies its fingerprint. The boolean is false when the cursor is absent or
// denotes different content; both are the same automatic recovery condition.
func (p *Publisher) rowsAfterCursor(ctx context.Context, cursor CursorSnapshot) ([]HistoryRow, bool, error) {
	page, err := p.messagePage(ctx, "", p.pageSize)
	if err != nil {
		return nil, false, err
	}
	if len(page) == 0 {
		if cursor.EmptyHistory {
			return nil, true, nil
		}
		return nil, false, nil
	}
	pages := [][]HistoryRow{page}
	if cursor.EmptyHistory {
		for len(page) == p.pageSize {
			older, err := p.olderPage(ctx, page)
			if err != nil {
				return nil, false, err
			}
			if len(older) == 0 {
				break
			}
			pages = append(pages, older)
			page = older
			if len(page) < p.pageSize {
				break
			}
		}
		return flattenHistoryPages(pages, len(pages)-1, 0), true, nil
	}
	for {
		if at := lastHistoryIDIndex(page, cursor.RowID); at >= 0 {
			if RowFingerprint(page[at]) != cursor.RowHash {
				return nil, false, nil
			}
			return flattenHistoryPages(pages, len(pages)-1, at+1), true, nil
		}
		if len(page) < p.pageSize {
			return nil, false, nil
		}
		older, err := p.olderPage(ctx, page)
		if err != nil {
			return nil, false, err
		}
		if len(older) == 0 {
			return nil, false, nil
		}
		pages = append(pages, older)
		page = older
	}
}

func (p *Publisher) olderPage(ctx context.Context, page []HistoryRow) ([]HistoryRow, error) {
	anchor := page[0].ID
	if anchor == "" {
		return nil, errors.New("relay publisher: cannot paginate before a row with an empty id")
	}
	older, err := p.messagePage(ctx, anchor, p.pageSize)
	if err != nil {
		return nil, fmt.Errorf("read older relay outbox page before %q: %w", anchor, err)
	}
	if len(older) != 0 && older[0].ID == anchor {
		return nil, errors.New("relay publisher: outbox pagination made no backward progress")
	}
	return older, nil
}

func lastHistoryIDIndex(rows []HistoryRow, id string) int {
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].ID == id {
			return i
		}
	}
	return -1
}

func flattenHistoryPages(pages [][]HistoryRow, oldestIndex, start int) []HistoryRow {
	var out []HistoryRow
	out = append(out, pages[oldestIndex][start:]...)
	for i := oldestIndex - 1; i >= 0; i-- {
		out = append(out, pages[i]...)
	}
	return out
}

// RowFingerprint is the stable content fingerprint stored beside an opaque
// row ID. The JSON array encoding makes field boundaries unambiguous, the
// body is canonicalized to agmsg's stored form, and the timestamp uses one
// UTC representation independent of the input zone.
func RowFingerprint(row HistoryRow) string {
	at := ""
	if !row.At.IsZero() {
		at = row.At.UTC().Format(time.RFC3339Nano)
	}
	encoded, err := json.Marshal([]string{row.Team, row.From, row.To, CanonicalBody(row.Body), at})
	//coverage:exempt json.Marshal cannot fail for a fixed string slice
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
