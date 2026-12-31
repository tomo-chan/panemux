package board

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"panemux/internal/relay"
)

// hostOperationTimeout bounds every individual Since/Send call the relay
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
	CurrentRouting func() Routing
	Clients        map[string]MessageClient // keyed by MessageClient.HostID()
	PaneHosts      map[string]string        // board-enabled pane ID -> host (a key into Clients)
	PersistCursors func(entries []CursorEntry) error
	Team           string
	Limit          int // steady-state row limit
	BackfillLimit  int // cold-start row limit
	// OperationTimeout bounds every individual Since/Send call against one
	// host. Zero (the default for every real caller) falls back to
	// hostOperationTimeout; tests that need to exercise the timeout itself
	// without an actual multi-second wait can set a small value here.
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
	cursor     string
	hasCursor  bool
	backfilled bool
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
		if state, exists := b.byEndpoint[endpoint]; exists && state.hasCursor {
			entries = append(entries, CursorEntry{Host: host, Team: team, Cursor: state.cursor, Endpoint: endpoint})
		}
	}
	return entries
}

// Relay is panemux's message poller: it reads every known host's transport
// team and relays cross-host messages. See
// docs/backend/agent-board/relay.md's Cross-host relay section for the full design this
// implements.
type Relay struct {
	ledger         *ownSendLedger
	clients        map[string]MessageClient
	paneHosts      map[string]string
	currentRouting func() Routing
	persist        func([]CursorEntry) error
	cursors        map[string]*cursorBook // host -> endpoint-scoped cursor history
	polling        map[string]bool
	lastPollErrors map[string]string
	team           string
	limit          int
	backfillLimit  int
	opTimeout      time.Duration
	mu             sync.Mutex
	persistDirty   bool
	persistMu      sync.Mutex
}

// NewRelay returns a Relay for cfg.
func NewRelay(cfg RelayConfig) *Relay {
	opTimeout := cfg.OperationTimeout
	if opTimeout <= 0 {
		opTimeout = hostOperationTimeout
	}
	return &Relay{
		ledger:         newOwnSendLedger(),
		clients:        cfg.Clients,
		paneHosts:      cfg.PaneHosts,
		currentRouting: cfg.CurrentRouting,
		persist:        cfg.PersistCursors,
		cursors:        make(map[string]*cursorBook),
		polling:        make(map[string]bool),
		lastPollErrors: make(map[string]string),
		team:           cfg.Team,
		limit:          cfg.Limit,
		backfillLimit:  cfg.BackfillLimit,
		opTimeout:      opTimeout,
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
		if e.Endpoint == "" {
			book.legacyCursor = e.Cursor
			book.hasLegacy = true
		} else {
			book.set(e.Endpoint, e.Cursor)
		}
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
	return book.adopt(endpoint)
}

// advanceEndpointCursor requires endpointCursor's book creation earlier in the
// same poll. Keeping that invariant in one place avoids a fallback path that
// production cannot reach.
func (r *Relay) advanceEndpointCursor(host, endpoint, cursor string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cursors[host].set(endpoint, cursor)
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

// Poll runs exactly one pass. The first successfully admitted read from each
// endpoint uses one BackfillLimit-sized Since call; later reads from that endpoint
// use the steady-state Limit. It processes returned rows and advances cursors.
// If PersistCursors is set, it is called when cursor ownership or value changed,
// and retried on every later pass until it reports success. Once the write is
// acknowledged, a poll that finds nothing new (the common steady-state case, and
// the permanent case for an operator with no board-enabled panes at all) must not
// turn into a disk write every single interval forever. Poll never panics on a
// per-host error; it logs and continues with the remaining hosts, returning a
// joined error only for callers that want to observe failures.
func (r *Relay) Poll(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("agent board relay: %w", err)
	}

	hosts := sortedHostKeys(r.routing().Clients)
	errs := make([]error, len(hosts)+1) // last slot is cursor persistence
	changes := make([]bool, len(hosts))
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
			var err error
			changes[i], err = r.pollHost(ctx, host)
			if err != nil {
				errs[i] = fmt.Errorf("host %q: %w", host, err)
			}
			r.logPollResult(host, errs[i])
		})
	}
	wg.Wait()
	changed := false
	for _, advanced := range changes {
		changed = changed || advanced
	}

	if r.persist != nil {
		r.persistMu.Lock()
		if changed {
			r.persistDirty = true
		}
		if r.persistDirty {
			if err := r.persist(r.Cursors()); err != nil {
				errs[len(hosts)] = fmt.Errorf("persisting relay cursors: %w", err)
			} else {
				r.persistDirty = false
			}
		}
		r.persistMu.Unlock()
	}

	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("agent board relay: %w", err)
	}
	return nil
}

// pollHost polls one host and reports whether cursor ownership or value changed.
func (r *Relay) pollHost(ctx context.Context, host string) (bool, error) {
	sourceRouting := r.routing()
	client := sourceRouting.Clients[host]
	if client == nil {
		return false, nil
	}
	endpoint, known := routingEndpoint(host, sourceRouting.Endpoints)
	if !known {
		return false, nil
	}
	cursor, _, cursorChanged := r.endpointCursor(host, endpoint)
	client, release, err := leaseMessages(client)
	if err != nil {
		return cursorChanged, err
	}
	defer release()

	limit := r.limit
	if !r.endpointBackfilled(host, endpoint) {
		limit = r.backfillLimit
	}
	sinceCtx, cancel := context.WithTimeout(ctx, r.opTimeout)
	rows, err := client.Since(sinceCtx, r.team, cursor, limit)
	cancel()
	if err != nil {
		if errors.Is(err, ErrMessagesUnavailable) {
			return cursorChanged, nil
		}
		return cursorChanged, fmt.Errorf("since: %w", err)
	}
	// Admit all involved destinations before consuming ledger entries, moving the
	// cursor, or consuming this endpoint's first-read backfill. A paused destination
	// leaves the source batch retryable with the same BackfillLimit window.
	routing := r.routing()
	leased, releaseDestinations, err := r.leaseDestinationClients(host, rows, routing, client)
	if err != nil {
		return cursorChanged, err
	}
	defer releaseDestinations()
	r.markEndpointBackfilled(host, endpoint)
	routing.Clients = leased
	failedDestinations := make(map[string]bool)
	for _, row := range rows {
		r.processRowUsing(ctx, host, row, routing, failedDestinations)
	}

	newCursor := lastRowID(rows, cursor)
	if newCursor == cursor {
		return cursorChanged, nil
	}
	if r.advanceEndpointCursor(host, endpoint, newCursor) {
		cursorChanged = true
	}
	return cursorChanged, nil
}

// leaseDestinationClients admits every destination needed by rows before any
// row is consumed. The returned release function owns every successful lease;
// if admission fails partway, leases already taken are released before the
// error reaches the caller.
func (r *Relay) leaseDestinationClients(
	host string, rows []Row, routing Routing, source MessageClient,
) (map[string]MessageClient, func(), error) {
	leased := map[string]MessageClient{host: source}
	releases := []func(){}
	releaseAll := func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}
	for _, row := range rows {
		target, ok := resolveRecipient(row.To, routing)
		dest := target.Host
		if !ok || row.From == SystemID || !r.senderEligibleUsing(host, row, routing) ||
			dest == "" || (dest == host && !strings.Contains(row.To, "@")) ||
			leased[dest] != nil || routing.Clients[dest] == nil {

			continue
		}
		client, release, err := leaseMessages(routing.Clients[dest])
		if err != nil {
			releaseAll()
			return nil, nil, err
		}
		releases = append(releases, release)
		leased[dest] = client
	}
	return leased, releaseAll, nil
}

// lastRowID returns the cursor to store after a poll: the id of the LAST
// row the transport returned, which is the newest one, since the response is
// ordered by a transport-native counter. IDs are opaque: the relay never parses
// or compares them. An empty
// response leaves the previous cursor in place.
func lastRowID(rows []Row, prev string) string {
	if len(rows) == 0 {
		return prev
	}
	return rows[len(rows)-1].ID
}

// processRow routes one accepted original. Qualified senders are copies (or
// forgeries), so they are never relayed again.
func (r *Relay) processRow(ctx context.Context, sourceHost string, row Row) {
	r.processRowUsing(ctx, sourceHost, row, r.routing(), nil)
}

func (r *Relay) processRowUsing(
	ctx context.Context, sourceHost string, row Row, routing Routing, failedDestinations map[string]bool,
) {
	target, ok := resolveRecipient(row.To, routing)
	if !ok || !r.validFromUsing(sourceHost, row, routing) {
		log.Printf("agent board relay: dropping invalid row from host %q: from %q to %q", sourceHost, row.From, row.To)
		return
	}

	row.Host = sourceHost
	if row.To == SystemID {
		return
	}
	if row.From == SystemID {
		// A ledger match is an already delivered system send, not a relay request.
		return
	}

	if target.Host == "" {
		// Ordinary unqualified names are local to agmsg; never search other hosts.
		return
	}
	qualified := strings.Contains(row.To, "@")
	if !qualified && target.Host == sourceHost {
		return
	}
	from := (Identity{Name: row.From, Host: sourceHost}).String()

	client := routing.Clients[target.Host]
	if client == nil {
		log.Printf("agent board relay: no client for host %q while relaying to pane %q", target.Host, row.To)
		return
	}
	if failedDestinations[target.Host] {
		return
	}
	sendCtx, cancel := context.WithTimeout(ctx, r.opTimeout)
	defer cancel()
	write := relay.Write{
		Source: relay.Source{Host: sourceHost, Team: row.Team, RowID: row.ID},
		Team:   row.Team, From: from, To: target.Name, Body: row.Body,
	}
	if err := client.WriteMessage(sendCtx, write); err != nil {
		log.Printf("agent board relay: relaying to host %q failed: %v", target.Host, err)
		if failedDestinations != nil && errors.Is(err, context.DeadlineExceeded) {
			failedDestinations[target.Host] = true
		}
	}
}

// resolveRecipient preserves unqualified pane routing for compatibility. A
// qualified address needs only a configured host, never a pane or roster entry.
func resolveRecipient(raw string, routing Routing) (Identity, bool) {
	id, err := ParseIdentity(raw)
	if err != nil {
		return Identity{}, false
	}
	if id.Host != "" {
		return id, routing.Clients[id.Host] != nil
	}
	id.Host = routing.PaneHosts[id.Name]
	return id, true
}

func (r *Relay) validFromUsing(sourceHost string, row Row, routing Routing) bool {
	if !r.senderEligibleUsing(sourceHost, row, routing) {
		return false
	}
	if row.From == SystemID {
		return r.ledger.Consume(sourceHost, row.Team, row.To, row.Body)
	}
	return true
}

// senderEligibleUsing is side-effect free so lease admission cannot consume a
// system send's ledger entry before the batch is admitted.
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

// Run polls every interval until ctx is canceled, running one immediate
// Poll first so the cold-start backfill happens as soon as possible rather
// than waiting a full interval.
func (r *Relay) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	r.runLoop(ctx, ticker.C)
}

// runLoop is Run's actual loop, factored out so tests can drive it with an
// injected tick channel instead of real time.
func (r *Relay) runLoop(ctx context.Context, tick <-chan time.Time) {
	var polls sync.WaitGroup
	defer polls.Wait()
	polls.Go(func() { _ = r.Poll(ctx) })
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			polls.Go(func() { _ = r.Poll(ctx) })
		}
	}
}

func (r *Relay) logPollResult(host string, err error) {
	state := ""
	if err != nil {
		state = err.Error()
	}
	r.mu.Lock()
	changed := state != r.lastPollErrors[host]
	r.lastPollErrors[host] = state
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
