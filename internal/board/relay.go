package board

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// hostOperationTimeout bounds every individual read, roster, or send call the relay
// makes against one host. Poll's own ctx is process-lifetime (canceled only
// on shutdown), so an operation deadline also bounds a half-open connection
// or wedged messaging process. Poll runs hosts concurrently: a slow source
// cannot hold up other hosts' delivery. Its own operations still need this
// deadline so the source eventually reports failure and its next poll can
// retry instead of waiting indefinitely.
const hostOperationTimeout = 10 * time.Second

// Routing is an immutable snapshot supplied by the composition root.
type Routing struct {
	PaneHosts map[string]string
	Clients   map[string]MessageClient
	// Endpoints carries the composition root's opaque destination identity for
	// each client key. A cursor belongs to one endpoint identity, not merely to
	// the ssh_connections alias that currently reaches it. In a non-nil
	// Endpoints map, an empty or missing identity means the destination is not
	// confirmed yet and the client must not be polled. A nil map is the
	// compatibility shape used by fixed-client tests and callers that predate
	// endpoint tracking; those clients use one stable synthetic endpoint per
	// client key.
	Endpoints map[string]string
}

// RelayConfig supplies fixed transports or a live routing snapshot. Building it
// (which hosts exist, which MessageClient reaches each, which board-enabled
// pane IDs live on which host) is the caller's job — internal/board does
// not import internal/config or internal/session, mirroring
// MessageClient/host.Runner's own existing dependency direction.
type RelayConfig struct {
	CurrentRouting   func() Routing
	Clients          map[string]MessageClient // keyed by stable host ID (panemux / ssh:<key>)
	PaneHosts        map[string]string        // board-enabled pane ID -> stable host ID
	PersistCursors   func(entries []CursorEntry) error
	Now              func() time.Time // supplies relay time; nil uses time.Now
	Team             string
	PollPageSize     int // steady-state rows per backward-pagination page
	BackfillPageSize int // rows per page on an endpoint's first read
	OperationTimeout time.Duration
}

// maxEndpointCursorsPerHost bounds cursor history for one source host/team.
// Eight covers ordinary end-point edits, host-key rotation, and temporary
// A→B→A corrections without letting repeated key regeneration grow the
// private cursor file without bound. Eviction is first-in first-out: reads
// are frequent and must not become cursor-file writes merely to refresh a
// least-recently-used order.
const maxEndpointCursorsPerHost = 8

// endpointCursorState is one endpoint's cursor and first-read state. They are
// evicted together so a returning endpoint cannot look already backfilled
// after its cursor was forgotten.
type endpointCursorState struct {
	failedSince  time.Time
	cursor       string
	failureRowID string
	hasCursor    bool
	backfilled   bool
	warningSent  bool
}

// cursorBook owns every endpoint cursor known for one source host/team,
// plus at most one pre-endpoint-tracking legacy cursor awaiting its first
// confirmed endpoint.
type cursorBook struct {
	byEndpoint   map[string]endpointCursorState
	legacyCursor string
	order        []string // insertion order, oldest first
	hasLegacy    bool
}

func newCursorBook() *cursorBook {
	return &cursorBook{byEndpoint: map[string]endpointCursorState{}}
}

// ensure admits endpoint to the bounded history even before it has rows. The
// backfill bit is part of the same slot, so FIFO eviction makes a returning
// endpoint cold again instead of falsely remembering that its first read
// already happened.
func (b *cursorBook) ensure(endpoint string) {
	if _, exists := b.byEndpoint[endpoint]; exists {
		return
	}
	b.byEndpoint[endpoint] = endpointCursorState{}
	b.order = append(b.order, endpoint)
	for len(b.order) > maxEndpointCursorsPerHost {
		delete(b.byEndpoint, b.order[0])
		b.order = b.order[1:]
	}
}

func (b *cursorBook) set(endpoint, cursor string) bool {
	b.ensure(endpoint)
	state := b.byEndpoint[endpoint]
	if state.hasCursor && state.cursor == cursor {
		return false
	}
	state.cursor = cursor
	state.hasCursor = true
	b.byEndpoint[endpoint] = state
	return true
}

// adopt returns endpoint's cursor. The first confirmed endpoint inherits the
// host's legacy cursor exactly once; until then the legacy cursor stays
// unowned so an unreachable or unidentified replacement cannot reinterpret it.
func (b *cursorBook) adopt(endpoint string) (cursor string, hasCursor bool, changed bool) {
	b.ensure(endpoint)
	if state := b.byEndpoint[endpoint]; state.hasCursor {
		return state.cursor, true, false
	}
	if !b.hasLegacy {
		return "", false, false
	}
	cursor = b.legacyCursor
	b.legacyCursor = ""
	b.hasLegacy = false
	b.set(endpoint, cursor)
	return cursor, true, true
}

func (b *cursorBook) backfilled(endpoint string) bool {
	return b.byEndpoint[endpoint].backfilled
}

func (b *cursorBook) markBackfilled(endpoint string) {
	b.ensure(endpoint)
	state := b.byEndpoint[endpoint]
	state.backfilled = true
	b.byEndpoint[endpoint] = state
}

func (b *cursorBook) entries(host, team string) []CursorEntry {
	var entries []CursorEntry
	if b.hasLegacy {
		entries = append(entries, CursorEntry{Host: host, Team: team, Cursor: b.legacyCursor})
	}
	for _, endpoint := range b.order {
		state, exists := b.byEndpoint[endpoint]
		if !exists || (!state.hasCursor && state.failureRowID == "") {
			continue
		}
		entries = append(entries, CursorEntry{
			Host: host, Team: team, Cursor: state.cursor, Endpoint: endpoint,
			FailureRowID: state.failureRowID, FailedSince: state.failedSince, WarningSent: state.warningSent,
		})
	}
	return entries
}

// Relay is panemux's message poller: it reads every known host's transport
// team and relays cross-host messages. See
// docs/backend/agent-board/relay.md's Cross-host relay section for the full design this
// implements.
type Relay struct {
	lastPollErrors map[pollErrorKey]string
	now            func() time.Time
	paneHosts      map[string]string
	currentRouting func() Routing
	persist        func([]CursorEntry) error
	cursors        map[string]*cursorBook
	sources        map[string]map[string]*sourceDeliveryState
	polling        map[string]bool
	clients        map[string]MessageClient
	ledger         *ownSendLedger
	team           string
	backfillSize   int
	opTimeout      time.Duration
	pollPageSize   int
	cursorVersion  uint64
	mu             sync.Mutex
	persistMu      sync.Mutex
	persistDirty   bool
}

// NewRelay returns a Relay for cfg.
func NewRelay(cfg RelayConfig) *Relay {
	opTimeout := cfg.OperationTimeout
	if opTimeout <= 0 {
		opTimeout = hostOperationTimeout
	}
	pollPageSize := cfg.PollPageSize
	if pollPageSize <= 0 {
		pollPageSize = 100
	}
	backfillSize := cfg.BackfillPageSize
	if backfillSize <= 0 {
		backfillSize = 1000
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Relay{
		ledger:         newOwnSendLedger(),
		clients:        cfg.Clients,
		paneHosts:      cfg.PaneHosts,
		currentRouting: cfg.CurrentRouting,
		persist:        cfg.PersistCursors,
		cursors:        make(map[string]*cursorBook),
		sources:        make(map[string]map[string]*sourceDeliveryState),
		polling:        make(map[string]bool),
		lastPollErrors: make(map[pollErrorKey]string),
		team:           cfg.Team,
		pollPageSize:   pollPageSize,
		backfillSize:   backfillSize,
		opTimeout:      opTimeout,
		now:            now,
	}
}

// LoadCursors seeds cursor state from a previously persisted snapshot. Call
// before the first Poll/Run. Entries for a different team than this Relay's
// own are ignored.
func (r *Relay) LoadCursors(entries []CursorEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range entries {
		if e.Team != r.team {
			continue
		}
		book := r.cursors[e.Host]
		if book == nil {
			book = newCursorBook()
			r.cursors[e.Host] = book
		}
		if e.Endpoint == "" && e.FailureRowID == "" {
			book.legacyCursor = e.Cursor
			book.hasLegacy = true
		} else {
			book.ensure(e.Endpoint)
			if e.Cursor != "" {
				book.set(e.Endpoint, e.Cursor)
			}
			if e.FailureRowID != "" {
				state := book.byEndpoint[e.Endpoint]
				state.failureRowID = e.FailureRowID
				state.failedSince = e.FailedSince
				state.warningSent = e.WarningSent
				book.byEndpoint[e.Endpoint] = state
			}
		}
		//mutation:exempt[INCREMENT_DECREMENT] equivalent: generation equality ignores the direction of change
		r.cursorVersion++
	}
}

// Cursors returns a snapshot of current cursor state in the same shape
// LoadCursors accepts, sorted by host for deterministic output. Entries for
// one host retain endpoint insertion order so the bounded FIFO history also
// survives a restart.
func (r *Relay) Cursors() []CursorEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	hosts := make([]string, 0, len(r.cursors))
	for host := range r.cursors {
		hosts = append(hosts, host)
	}
	sort.Strings(hosts)
	var entries []CursorEntry
	for _, host := range hosts {
		entries = append(entries, r.cursors[host].entries(host, r.team)...)
	}
	return entries
}

func routingEndpoint(host string, endpoints map[string]string) (string, bool) {
	if endpoints == nil {
		// Compatibility callers have no endpoint identities. The empty key is
		// safe here because non-nil production routing never treats it as known.
		return "", true
	}
	endpoint, exists := endpoints[host]
	if !exists || endpoint == "" {
		return "", false
	}
	return endpoint, true
}

// endpointCursor returns the cursor belonging to host's confirmed endpoint.
// Migrating a legacy cursor is cursor state that must reach disk even when
// the poll itself returns no rows.
func (r *Relay) endpointCursor(host, endpoint string) (cursor string, hasCursor bool, changed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	book := r.cursors[host]
	if book == nil {
		book = newCursorBook()
		r.cursors[host] = book
	}
	cursor, hasCursor, changed = book.adopt(endpoint)
	if changed {
		//mutation:exempt[INCREMENT_DECREMENT] equivalent: generation equality ignores the direction of change
		r.cursorVersion++
	}
	return cursor, hasCursor, changed
}

// advanceEndpointCursor requires endpointCursor's book creation earlier in the
// same poll. Keeping that invariant in one place avoids a fallback path that
// production cannot reach.
func (r *Relay) advanceEndpointCursor(host, endpoint, cursor string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	book := r.cursors[host]
	changed := book.set(endpoint, cursor)
	state := book.byEndpoint[endpoint]
	if state.failureRowID == cursor && state.failureRowID != "" {
		state.failureRowID = ""
		state.failedSince = time.Time{}
		state.warningSent = false
		book.byEndpoint[endpoint] = state
		changed = true
	}
	if changed {
		//mutation:exempt[INCREMENT_DECREMENT] equivalent: generation equality ignores the direction of change
		r.cursorVersion++
	}
	return changed
}

// setEndpointFailure records the head row's retry timing in the same snapshot
// generation as the endpoint cursor. Returning whether it changed lets the
// caller avoid a cursor-file write for every repeated transport failure.
func (r *Relay) setEndpointFailure(host, endpoint, rowID string, failedSince time.Time, warningSent bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	book := r.cursors[host]
	book.ensure(endpoint)
	state := book.byEndpoint[endpoint]
	if state.failureRowID == rowID && state.failedSince.Equal(failedSince) && state.warningSent == warningSent {
		return
	}
	state.failureRowID = rowID
	state.failedSince = failedSince
	state.warningSent = warningSent
	book.byEndpoint[endpoint] = state
	//mutation:exempt[INCREMENT_DECREMENT] equivalent: generation equality ignores the direction of change
	r.cursorVersion++
}

// applyEndpointFailure restores retry timing only when the head row after a
// restart is the same row that was failing when the snapshot was written.
func (r *Relay) applyEndpointFailure(host, endpoint string, delivery *sourceDeliveryState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(delivery.pending) == 0 {
		return
	}
	state := r.cursors[host].byEndpoint[endpoint]
	if state.failureRowID == "" || state.failureRowID != delivery.pending[0].row.ID {
		return
	}
	delivery.pending[0].failedSince = state.failedSince
	delivery.pending[0].warningSent = state.warningSent
}

func (r *Relay) endpointBackfilled(host, endpoint string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	book := r.cursors[host]
	return book != nil && book.backfilled(endpoint)
}

// markEndpointBackfilled has the same endpointCursor-created-book invariant as
// advanceEndpointCursor.
func (r *Relay) markEndpointBackfilled(host, endpoint string) {
	r.mu.Lock()
	r.cursors[host].markBackfilled(endpoint)
	r.mu.Unlock()
}

const (
	deliveryWarningAfter = 10 * time.Minute
	deliveryGiveUpAfter  = 24 * time.Hour
)

var errRelayPossibleLoss = errors.New("possible loss: relay cursor is absent from the source message history")

type pendingDeliveryRow struct {
	firstSeenAt    time.Time
	failedSince    time.Time
	row            Row
	targetHost     string
	warningSent    bool
	cursorAdvanced bool
}

type sourceDeliveryState struct {
	pending      []pendingDeliveryRow
	possibleLoss bool
}

// DestinationDeliveryStatus is the relay's in-memory retry-queue view for one
// destination host. It is operational state, not a second message store: rows
// not yet read because an earlier row is retrying are not part of the count.
type DestinationDeliveryStatus struct {
	Pending          int
	OldestPendingFor time.Duration
}

// DeliveryStatus is the small status port diagnostics callers can poll. A
// possible loss means one source cursor no longer exists in that source's
// history; the relay refuses to skip forward silently.
type DeliveryStatus struct {
	ByDestination map[string]DestinationDeliveryStatus
	PossibleLoss  bool
}

// Poll runs exactly one pass. A poll whose cursor write is still unacknowledged
// first retries that write and does not read or deliver more rows until the
// write succeeds. Hosts inside one pass still run concurrently, but Poll itself
// is synchronous; Run never starts a second pass while one is alive.
func (r *Relay) Poll(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("agent board relay: %w", err)
	}
	if r.persistenceDirty() {
		if err := r.persistCursors(); err != nil {
			err = fmt.Errorf("agent board relay: persisting relay cursors before new delivery: %w", err)
			r.logPollResult("<relay>", "", err)
			return err
		}
	}
	r.logPollResult("<relay>", "", nil)

	hosts := sortedHostKeys(r.routing().Clients)
	errs := make([]error, len(hosts))
	var wg sync.WaitGroup
	for i, host := range hosts {
		r.mu.Lock()
		busy := r.polling[host]
		if !busy {
			r.polling[host] = true
		}
		r.mu.Unlock()
		if busy {
			continue
		}
		wg.Go(func() {
			defer func() { r.mu.Lock(); delete(r.polling, host); r.mu.Unlock() }()
			endpoint, err := r.pollHost(ctx, host)
			if err != nil {
				errs[i] = fmt.Errorf("host %q: %w", host, err)
			}
			r.logPollResult(host, endpoint, errs[i])
		})
	}
	wg.Wait()

	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("agent board relay: %w", err)
	}
	return nil
}

func (r *Relay) persistenceDirty() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.persist != nil && r.persistDirty
}

func (r *Relay) cursorSnapshot() ([]CursorEntry, uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	hosts := make([]string, 0, len(r.cursors))
	for host := range r.cursors {
		hosts = append(hosts, host)
	}
	sort.Strings(hosts)
	var entries []CursorEntry
	for _, host := range hosts {
		entries = append(entries, r.cursors[host].entries(host, r.team)...)
	}
	return entries, r.cursorVersion
}

// persistCursors writes one coherent cursor snapshot. If another host advances
// a cursor while the write is in flight, success for the older snapshot leaves
// the dirty bit set instead of falsely acknowledging the newer state.
func (r *Relay) persistCursors() error {
	if r.persist == nil {
		return nil
	}
	r.persistMu.Lock()
	defer r.persistMu.Unlock()
	entries, version := r.cursorSnapshot()
	err := r.persist(entries)
	r.mu.Lock()
	if err != nil || r.cursorVersion != version {
		r.persistDirty = true
	} else {
		r.persistDirty = false
	}
	r.mu.Unlock()
	if err != nil {
		return fmt.Errorf("persisting relay cursors: %w", err)
	}
	return nil
}

// sourceState returns the retry state belonging to one endpoint of one
// source host. Endpoints of the same alias are independent streams: pending
// rows read from endpoint A are retained for endpoint A while endpoint B
// accumulates its own, so a temporary replacement neither re-reads A's rows
// nor drops them. States are pruned once their endpoint falls out of the
// bounded cursor history — a returning endpoint is cold then anyway, because
// its cursor was evicted with the same slot. endpointCursor creates the book
// and ensures the current endpoint earlier in the same poll, so both are
// invariants here rather than fallback cases.
func (r *Relay) sourceState(host, endpoint string) *sourceDeliveryState {
	r.mu.Lock()
	defer r.mu.Unlock()
	byEndpoint := r.sources[host]
	if byEndpoint == nil {
		byEndpoint = map[string]*sourceDeliveryState{}
		r.sources[host] = byEndpoint
	}
	book := r.cursors[host]
	for known := range byEndpoint {
		if _, retained := book.byEndpoint[known]; !retained {
			delete(byEndpoint, known)
		}
	}
	state := byEndpoint[endpoint]
	if state == nil {
		state = &sourceDeliveryState{}
		byEndpoint[endpoint] = state
	}
	return state
}

func (r *Relay) pendingLen(state *sourceDeliveryState) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(state.pending)
}

func (r *Relay) setPending(state *sourceDeliveryState, rows []Row) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	state.pending = make([]pendingDeliveryRow, 0, len(rows))
	for _, row := range rows {
		state.pending = append(state.pending, pendingDeliveryRow{row: row, firstSeenAt: now})
	}
}

func (r *Relay) frontPending(state *sourceDeliveryState) (pendingDeliveryRow, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(state.pending) == 0 {
		return pendingDeliveryRow{}, false
	}
	return state.pending[0], true
}

func (r *Relay) updateFrontPending(state *sourceDeliveryState, row pendingDeliveryRow) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(state.pending) != 0 {
		state.pending[0] = row
	}
}

func (r *Relay) popPending(state *sourceDeliveryState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	state.pending = state.pending[1:]
}

func (r *Relay) sourcePossibleLoss(state *sourceDeliveryState) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return state.possibleLoss
}

func (r *Relay) markSourcePossibleLoss(state *sourceDeliveryState) {
	r.mu.Lock()
	state.possibleLoss = true
	r.mu.Unlock()
}

func (r *Relay) pollHost(ctx context.Context, host string) (string, error) {
	sourceRouting := r.routing()
	client := sourceRouting.Clients[host]
	if client == nil {
		return "", nil
	}
	endpoint, known := routingEndpoint(host, sourceRouting.Endpoints)
	if !known {
		return "", nil
	}
	cursor, _, cursorChanged := r.endpointCursor(host, endpoint)
	if cursorChanged {
		if err := r.persistCursors(); err != nil {
			return endpoint, err
		}
	}
	state := r.sourceState(host, endpoint)
	if r.sourcePossibleLoss(state) {
		return endpoint, errRelayPossibleLoss
	}
	if r.pendingLen(state) == 0 {
		if err := r.fillPending(ctx, host, endpoint, client, cursor, state); err != nil {
			return endpoint, err
		}
	}
	err := r.processPending(ctx, host, endpoint, client, state)
	return endpoint, err
}

func (r *Relay) fillPending(
	ctx context.Context, host, endpoint string, client MessageClient, cursor string, state *sourceDeliveryState,
) error {
	leased, release, err := leaseMessages(client)
	if err != nil {
		return err
	}
	defer release()
	pageSize := r.pollPageSize
	if !r.endpointBackfilled(host, endpoint) {
		pageSize = r.backfillSize
	}
	rows, err := r.rowsAfterCursor(ctx, leased, cursor, pageSize)
	if err != nil {
		if errors.Is(err, ErrMessagesUnavailable) {
			return nil
		}
		if errors.Is(err, errRelayPossibleLoss) {
			r.markSourcePossibleLoss(state)
			log.Printf("agent board relay: host %q endpoint cursor cannot be found; possible loss", host)
		}
		return err
	}
	r.markEndpointBackfilled(host, endpoint)
	r.setPending(state, rows)
	r.applyEndpointFailure(host, endpoint, state)
	return nil
}

func (r *Relay) messagePage(ctx context.Context, client MessageClient, beforeID string, limit int) ([]Row, error) {
	pageCtx, cancel := context.WithTimeout(ctx, r.opTimeout)
	defer cancel()
	rows, err := client.MessagesBefore(pageCtx, r.team, beforeID, limit)
	if err != nil {
		return nil, fmt.Errorf("read messages before %q: %w", beforeID, err)
	}
	return rows, nil
}

// rowsAfterCursor reads backwards by page until it finds cursor. The page size
// bounds one SSH read, never the amount of backlog that may be delivered.
func (r *Relay) rowsAfterCursor(ctx context.Context, client MessageClient, cursor string, pageSize int) ([]Row, error) {
	if pageSize <= 0 {
		return nil, errors.New("agent board relay: page size must be positive")
	}
	page, err := r.messagePage(ctx, client, "", pageSize)
	if err != nil {
		return nil, fmt.Errorf("read newest message page: %w", err)
	}
	if len(page) == 0 {
		if cursor == "" {
			return nil, nil
		}
		return nil, errRelayPossibleLoss
	}
	pages := [][]Row{page}
	if cursor == "" {
		for len(page) == pageSize {
			older, err := r.olderPageWithSize(ctx, client, page, pageSize)
			if err != nil {
				return nil, err
			}
			if len(older) == 0 {
				break
			}
			pages = append(pages, older)
			page = older
			if len(page) < pageSize {
				break
			}
		}
		return flattenPages(pages, len(pages)-1, 0), nil
	}
	for {
		if at := lastIDIndex(page, cursor); at >= 0 {
			return flattenPages(pages, len(pages)-1, at+1), nil
		}
		if len(page) < pageSize {
			return nil, errRelayPossibleLoss
		}
		older, err := r.olderPageWithSize(ctx, client, page, pageSize)
		if err != nil {
			return nil, err
		}
		if len(older) == 0 {
			return nil, errRelayPossibleLoss
		}
		pages = append(pages, older)
		page = older
	}
}

func (r *Relay) olderPageWithSize(ctx context.Context, client MessageClient, page []Row, pageSize int) ([]Row, error) {
	anchor := page[0].ID
	if anchor == "" {
		return nil, errors.New("agent board relay: cannot paginate before a row with an empty id")
	}
	older, err := r.messagePage(ctx, client, anchor, pageSize)
	if err != nil {
		return nil, fmt.Errorf("read older message page before %q: %w", anchor, err)
	}
	if len(older) != 0 && older[0].ID == anchor {
		return nil, errors.New("agent board relay: message pagination made no backward progress")
	}
	return older, nil
}

func lastIDIndex(rows []Row, id string) int {
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].ID == id {
			return i
		}
	}
	return -1
}

func flattenPages(pages [][]Row, oldestIndex, start int) []Row {
	var out []Row
	out = append(out, pages[oldestIndex][start:]...)
	for i := oldestIndex - 1; i >= 0; i-- {
		out = append(out, pages[i]...)
	}
	return out
}

func (r *Relay) processPending(
	ctx context.Context, sourceHost, endpoint string, sourceClient MessageClient, state *sourceDeliveryState,
) error {
	rosters := map[deliveryRosterKey]deliveryRosterEntry{}
	for {
		pending, ok := r.frontPending(state)
		if !ok {
			return nil
		}
		if pending.cursorAdvanced {
			r.popPending(state)
			continue
		}
		pending, complete, err := r.processDeliveryRow(ctx, sourceHost, endpoint, sourceClient, pending, r.routing(), rosters)
		if !complete {
			r.updateFrontPending(state, pending)
			return err
		}
		r.advanceEndpointCursor(sourceHost, endpoint, pending.row.ID)
		pending.cursorAdvanced = true
		r.updateFrontPending(state, pending)
		if err := r.persistCursors(); err != nil {
			return err
		}
		r.popPending(state)
	}
}

type deliveryTarget struct {
	identity   Identity
	reason     string
	targetHost string
	deliver    bool
	incorrect  bool
	notify     bool
}

func resolveDeliveryTarget(sourceHost string, row Row, routing Routing) deliveryTarget {
	id, err := ParseIdentity(row.To)
	if err != nil {
		return deliveryTarget{incorrect: true, reason: fmt.Sprintf("invalid recipient address %q", row.To)}
	}
	if id.Host != "" {
		if routing.Clients[id.Host] == nil {
			return deliveryTarget{
				identity: id, incorrect: true, notify: true,
				reason: fmt.Sprintf("unknown host %q", id.Host), targetHost: id.Host,
			}
		}
		return deliveryTarget{identity: id, deliver: true, targetHost: id.Host}
	}
	id.Host = routing.PaneHosts[id.Name]
	if id.Host == "" || (id.Host == sourceHost && !strings.Contains(row.To, "@")) {
		return deliveryTarget{identity: id}
	}
	return deliveryTarget{identity: id, deliver: true, targetHost: id.Host}
}

type deliveryRosterKey struct {
	host     string
	endpoint string
	team     string
}

type deliveryRosterEntry struct {
	members []string
	listed  bool
}

func (r *Relay) processDeliveryRow(
	ctx context.Context, sourceHost, sourceEndpoint string, sourceClient MessageClient,
	pending pendingDeliveryRow, routing Routing, rosters map[deliveryRosterKey]deliveryRosterEntry,
) (pendingDeliveryRow, bool, error) {
	row := pending.row
	if !r.validFromUsing(sourceHost, sourceEndpoint, row, routing) {
		log.Printf("agent board relay: dropping invalid row from host %q: from %q to %q", sourceHost, row.From, row.To)
		return pending, true, nil
	}
	row.Host = sourceHost
	if row.To == SystemID || row.From == SystemID {
		return pending, true, nil
	}
	target := resolveDeliveryTarget(sourceHost, row, routing)
	pending.targetHost = target.targetHost
	if !target.deliver {
		if target.incorrect {
			return r.completeIncorrectDelivery(
				ctx, sourceHost, sourceEndpoint, sourceClient, pending, target.reason, target.notify)
		}
		return pending, true, nil
	}
	targetEndpoint, known := routingEndpoint(target.targetHost, routing.Endpoints)
	if !known {
		return r.noteDeliveryFailure(ctx, sourceClient, sourceHost, sourceEndpoint, pending,
			fmt.Errorf("destination host %q has no confirmed endpoint", target.targetHost))
	}
	client := routing.Clients[target.targetHost]
	if client == nil {
		return r.completeIncorrectDelivery(ctx, sourceHost, sourceEndpoint, sourceClient, pending,
			fmt.Sprintf("unknown host %q", target.targetHost), true)
	}
	attempt := r.writeDeliveryAttempt(ctx, sourceHost, sourceEndpoint, client, targetEndpoint, target, row, rosters)
	if attempt.incorrectRecipient != "" {
		return r.completeIncorrectDelivery(
			ctx, sourceHost, sourceEndpoint, sourceClient, pending, attempt.incorrectRecipient, true)
	}
	if errors.Is(attempt.err, ErrMessageWriterMissing) {
		return r.completeIncorrectDelivery(ctx, sourceHost, sourceEndpoint, sourceClient, pending,
			fmt.Sprintf("destination host %q has no panemux-agent", target.targetHost), true)
	}
	if errors.Is(attempt.err, ErrUnsupportedMessage) {
		log.Printf("agent board relay: dropping unsupported row from host %q: %v", sourceHost, attempt.err)
		return pending, true, nil
	}
	if attempt.err != nil {
		log.Printf("agent board relay: relaying to host %q failed: %v", target.targetHost, attempt.err)
		return r.noteDeliveryFailure(ctx, sourceClient, sourceHost, sourceEndpoint, pending,
			fmt.Errorf("write destination host %q: %w", target.targetHost, attempt.err))
	}
	return pending, true, nil
}

type deliveryAttemptResult struct {
	err                error
	incorrectRecipient string
}

// writeDeliveryAttempt ends before failure notifications so a notice written
// back to the source never nests inside a still-held destination lease.
func (r *Relay) writeDeliveryAttempt(
	ctx context.Context, sourceHost, sourceEndpoint string, client MessageClient, targetEndpoint string,
	target deliveryTarget, row Row, rosters map[deliveryRosterKey]deliveryRosterEntry,
) deliveryAttemptResult {
	leased, release, err := leaseMessages(client)
	if err != nil {
		return deliveryAttemptResult{err: err}
	}
	defer release()
	rosterKey := deliveryRosterKey{host: target.targetHost, endpoint: targetEndpoint, team: row.Team}
	roster, err := r.destinationRoster(ctx, leased, rosterKey, rosters)
	if err != nil {
		return deliveryAttemptResult{err: fmt.Errorf("read destination roster: %w", err)}
	}
	if roster.listed && !slices.Contains(roster.members, target.identity.Name) {
		return deliveryAttemptResult{
			incorrectRecipient: fmt.Sprintf("unknown recipient %q on host %q", target.identity.Name, target.targetHost),
		}
	}
	from := (Identity{Name: row.From, Host: sourceHost}).String()
	sendCtx, cancel := context.WithTimeout(ctx, r.opTimeout)
	if writer, ok := leased.(MessageWriter); ok {
		err = writer.WriteMessage(sendCtx, MessageWrite{
			ID:   MessageWriteID{SourceEndpoint: sourceEndpoint, Team: row.Team, RowID: row.ID},
			Team: row.Team, From: from, To: target.identity.Name, Body: row.Body,
		})
	} else {
		err = leased.Send(sendCtx, row.Team, from, target.identity.Name, row.Body)
	}
	cancel()
	return deliveryAttemptResult{err: err}
}

func (r *Relay) destinationRoster(
	ctx context.Context, leased MessageClient, key deliveryRosterKey,
	rosters map[deliveryRosterKey]deliveryRosterEntry,
) (deliveryRosterEntry, error) {
	if roster, cached := rosters[key]; cached {
		return roster, nil
	}
	roster := deliveryRosterEntry{}
	if lister, ok := leased.(MessageMemberLister); ok {
		membersCtx, cancel := context.WithTimeout(ctx, r.opTimeout)
		members, err := lister.Members(membersCtx, key.team)
		cancel()
		if err != nil {
			return deliveryRosterEntry{}, fmt.Errorf("list destination members: %w", err)
		}
		roster.members = members
		roster.listed = true
	}
	rosters[key] = roster
	return roster, nil
}

func (r *Relay) completeIncorrectDelivery(
	ctx context.Context, sourceHost, sourceEndpoint string, sourceClient MessageClient,
	pending pendingDeliveryRow, reason string, notify bool,
) (pendingDeliveryRow, bool, error) {
	log.Printf("agent board relay: message to pane %q from host %q was not delivered: %s",
		pending.row.To, sourceHost, reason)
	if !notify {
		return pending, true, nil
	}
	body := fmt.Sprintf("panemux relay: message to %q was not delivered: %s", pending.row.To, reason)
	if err := r.sendDeliveryNotice(
		ctx, sourceClient, sourceEndpoint, pending.row, deliveryNoticeIncorrect, body,
	); err != nil {
		return pending, false, fmt.Errorf("write non-delivery notice: %w", err)
	}
	return pending, true, nil
}

func (r *Relay) noteDeliveryFailure(
	ctx context.Context, sourceClient MessageClient, sourceHost, sourceEndpoint string,
	pending pendingDeliveryRow, cause error,
) (pendingDeliveryRow, bool, error) {
	now := r.now()
	metadataChanged := false
	if pending.failedSince.IsZero() {
		pending.failedSince = now
		metadataChanged = true
	}
	elapsed := now.Sub(pending.failedSince)
	if elapsed >= deliveryGiveUpAfter {
		body := fmt.Sprintf("panemux relay: message to %q was not delivered after 24 hours; giving up", pending.row.To)
		if err := r.sendDeliveryNotice(
			ctx, sourceClient, sourceEndpoint, pending.row, deliveryNoticeFinal, body,
		); err != nil {
			return pending, false, fmt.Errorf("write final non-delivery notice: %w", err)
		}
		return pending, true, nil
	}
	if elapsed >= deliveryWarningAfter && !pending.warningSent {
		body := fmt.Sprintf("panemux relay: message to %q is still undelivered after 10 minutes; retrying", pending.row.To)
		if err := r.sendDeliveryNotice(
			ctx, sourceClient, sourceEndpoint, pending.row, deliveryNoticeWarning, body,
		); err == nil {
			pending.warningSent = true
			metadataChanged = true
		} else {
			log.Printf("agent board relay: writing delivery warning failed: %v", err)
		}
	}
	if metadataChanged {
		r.setEndpointFailure(sourceHost, sourceEndpoint, pending.row.ID, pending.failedSince, pending.warningSent)
		if err := r.persistCursors(); err != nil {
			return pending, false, err
		}
	}
	return pending, false, cause
}

const (
	deliveryNoticeIncorrect = "incorrect"
	deliveryNoticeWarning   = "warning"
	deliveryNoticeFinal     = "final"
)

// deliveryNoticeWrite gives a notice its own synthetic source stream. Real
// endpoint identities are "local" or sshkey fingerprints, so the relay-notice
// prefix cannot collide with a user-row stream; the row ID remains scoped to
// the row whose notice is being written.
func deliveryNoticeWrite(sourceEndpoint string, row Row, kind, body string) MessageWrite {
	return MessageWrite{
		ID: MessageWriteID{
			SourceEndpoint: "relay-notice:" + sourceEndpoint,
			Team:           row.Team,
			RowID:          kind + ":" + row.ID,
		},
		Team: row.Team, From: SystemID, To: row.From, Body: body,
	}
}

func (r *Relay) sendDeliveryNotice(
	ctx context.Context, source MessageClient, sourceEndpoint string, row Row, kind, body string,
) error {
	leased, release, err := leaseMessages(source)
	if err != nil {
		return err
	}
	defer release()
	noticeCtx, cancel := context.WithTimeout(ctx, r.opTimeout)
	defer cancel()
	r.ledger.Record(source.HostID(), sourceEndpoint, row.Team, row.From, body)
	write := deliveryNoticeWrite(sourceEndpoint, row, kind, body)
	if writer, ok := leased.(MessageWriter); ok {
		err = writer.WriteMessage(noticeCtx, write)
	} else {
		err = leased.Send(noticeCtx, row.Team, SystemID, row.From, body)
	}
	if err != nil {
		r.ledger.Forget(source.HostID(), sourceEndpoint, row.Team, row.From, body)
		return fmt.Errorf("send system notice: %w", err)
	}
	return nil
}

func (r *Relay) validFromUsing(sourceHost, sourceEndpoint string, row Row, routing Routing) bool {
	if !r.senderEligibleUsing(sourceHost, row, routing) {
		return false
	}
	if row.From == SystemID {
		return r.ledger.Consume(sourceHost, sourceEndpoint, row.Team, row.To, row.Body)
	}
	return true
}

// senderEligibleUsing is side-effect free so destination admission cannot
// consume a system send's ledger entry before the row is written.
func (r *Relay) senderEligibleUsing(sourceHost string, row Row, routing Routing) bool {
	id, err := ParseIdentity(row.From)
	if row.Team != r.team || err != nil || id.Host != "" {
		return false
	}
	if row.From == SystemID {
		return true
	}
	owner, known := routing.PaneHosts[row.From]
	return !known || owner == sourceHost
}

// DeliveryStatus returns a snapshot of the in-memory retry queues. The duration
// uses the same injected clock as delivery failure notifications.
func (r *Relay) DeliveryStatus() DeliveryStatus {
	routing := r.routing()
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	result := DeliveryStatus{ByDestination: map[string]DestinationDeliveryStatus{}}
	for sourceHost, byEndpoint := range r.sources {
		for _, state := range byEndpoint {
			result.PossibleLoss = result.PossibleLoss || state.possibleLoss
			for _, pending := range state.pending {
				destination := pending.targetHost
				if destination == "" {
					target := resolveDeliveryTarget(sourceHost, pending.row, routing)
					destination = target.targetHost
				}
				if destination == "" {
					continue
				}
				status := result.ByDestination[destination]
				status.Pending++
				since := pending.failedSince
				if since.IsZero() {
					since = pending.firstSeenAt
				}
				if !since.IsZero() {
					status.OldestPendingFor = max(status.OldestPendingFor, now.Sub(since))
				}
				result.ByDestination[destination] = status
			}
		}
	}
	return result
}

// Run polls every interval until ctx is canceled, running one immediate Poll
// first. The loop is synchronous: time.Ticker already drops receiver-late
// ticks, so a slow or blocked pass cannot accumulate poll goroutines.
func (r *Relay) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	r.runLoop(ctx, ticker.C)
}

// runLoop is Run's actual loop, factored out so tests can drive it with an
// injected tick channel instead of real time.
func (r *Relay) runLoop(ctx context.Context, tick <-chan time.Time) {
	_ = r.Poll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			_ = r.Poll(ctx)
		}
	}
}

// pollErrorKey scopes poll-error deduplication to one endpoint. The same
// failure text on a replacement endpoint is new state the operator has not
// seen yet, so it must log again rather than be suppressed as a duplicate
// of the old endpoint's error.
type pollErrorKey struct {
	host     string
	endpoint string
}

func (r *Relay) logPollResult(host, endpoint string, err error) {
	state := ""
	if err != nil {
		state = err.Error()
	}
	key := pollErrorKey{host: host, endpoint: endpoint}
	r.mu.Lock()
	changed := state != r.lastPollErrors[key]
	r.lastPollErrors[key] = state
	r.mu.Unlock()
	if changed && err != nil {
		log.Printf("agent board relay: poll error: %v", err)
	}
}

func (r *Relay) routing() Routing {
	if r.currentRouting != nil {
		return r.currentRouting()
	}
	return Routing{PaneHosts: r.paneHosts, Clients: r.clients}
}

func sortedHostKeys(m map[string]MessageClient) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
