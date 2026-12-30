package board

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// defaultOwnSendLedgerTTL is how long a recorded Send stays matchable
// against a later-observed row. "A few poll intervals" per
// docs/backend/agent-board/relay.md — the relay this ledger
// backs polls every few seconds, so this comfortably covers a handful of
// poll cycles without accumulating stale entries indefinitely.
const defaultOwnSendLedgerTTL = 30 * time.Second

// ownSendKey identifies one Send call for own-send-ledger matching purposes.
// Endpoint is the destination identity the send was written through: a row
// read back from a replacement endpoint's stream must not authenticate
// against a send that went to the old endpoint, so the endpoint is part of
// the match rather than a fact about the host alias. Body is stored only as
// a hash, since the ledger's job is matching, not re-displaying content.
type ownSendKey struct {
	DestHost string
	Endpoint string
	Team     string
	To       string
	BodyHash string
}

// ownSendLedger is a short-lived, in-memory record of Send calls panemux
// itself has issued through the messaging component, used
// only to verify a row the relay later observes with From == SystemID
// actually corresponds to one of panemux's own sends — the message transport
// never checks From against a roster, so an ordinary board pane could
// otherwise forge that identity. See docs/backend/agent-board/relay.md and
// docs/security/agent-board.md.
//
// entries is a multiset, not a set: it holds one expiry per occurrence of a
// key, not one expiry per distinct key. Two sends with the identical
// (destHost, endpoint, team, to, body) — a duplicate message, which is ordinary
// input, not an attack — are two real, independent sends that will each
// produce their own row on the destination host. A plain map keyed by
// ownSendKey can only remember one of them: the second Record would
// overwrite the first, so only one of the two real rows would ever
// Consume successfully and the other would be dropped as "invalid from"
// and silently vanish from history, even though panemux really did send
// both. Storing a slice of expiries per key — one appended per Record, one
// removed per Consume/Forget — lets the ledger represent "N sends with this
// shape are currently in flight or awaiting poll-back" instead of just
// "a send with this shape happened once."
type ownSendLedger struct {
	entries map[ownSendKey][]time.Time // value is one expiry per occurrence
	now     func() time.Time
	// trace, when non-nil, is called once per Record/Consume/Forget with
	// that call's own transition. It is nil in production — newOwnSendLedger
	// never sets it — and exists so Tier 1 of issue #168's model-checking
	// split can replay this ledger's real transitions against the table TLC
	// exported from spec/agentboard/OwnSendLedger.tla. Nothing else may be
	// hung off it: it is called with l.mu held, so a callback that reaches
	// back into the ledger deadlocks.
	trace func(ownSendLedgerStep)
	mu    sync.Mutex
	ttl   time.Duration
}

// ledgerCounts abstracts one key's occurrences the way
// spec/agentboard/OwnSendLedger.tla does: those already past their expiry
// that Consume has not yet dropped, and those still matchable. The struct
// tags are there because the exported transition table decodes into this
// type; production never marshals it.
type ledgerCounts struct {
	Expired int `json:"expired"`
	Live    int `json:"live"`
}

// The action and result names spec/agentboard/OwnSendLedger.tla uses. The
// spec splits Consume and Forget further, by which case applies; these are
// the names the methods themselves can report.
const (
	ledgerActionRecord  = "Record"
	ledgerActionConsume = "Consume"
	ledgerActionForget  = "Forget"

	ledgerResultTrue  = "TRUE"
	ledgerResultFalse = "FALSE"
	ledgerNoResult    = "-"
)

// ownSendLedgerStep is one ledger transition as the model sees it: which key
// the call named, what it did, what it returned, and every key's counts on
// either side of it. Every key rather than only the one named, because the
// spec models a single key and assumes keys do not interfere — an assumption
// only a snapshot of the others can check.
type ownSendLedgerStep struct {
	Before map[ownSendKey]ledgerCounts
	After  map[ownSendKey]ledgerCounts
	Action string
	Result string
	Key    ownSendKey
}

// countsLocked snapshots every key's counts as of now, or returns nil when
// nothing is tracing. Callers hold l.mu.
func (l *ownSendLedger) countsLocked(now time.Time) map[ownSendKey]ledgerCounts {
	if l.trace == nil {
		return nil
	}
	snapshot := make(map[ownSendKey]ledgerCounts, len(l.entries))
	for key, expiries := range l.entries {
		var counts ledgerCounts
		for _, expiry := range expiries {
			if now.After(expiry) {
				counts.Expired++
			} else {
				counts.Live++
			}
		}
		snapshot[key] = counts
	}
	return snapshot
}

// emitLocked reports one completed transition. `now` is the same instant the
// operation itself used, so the two snapshots differ only by what the
// operation did and never by the clock having moved between them.
func (l *ownSendLedger) emitLocked(
	now time.Time, key ownSendKey, action, result string, before map[ownSendKey]ledgerCounts,
) {
	if l.trace == nil {
		return
	}
	l.trace(ownSendLedgerStep{
		Key:    key,
		Action: action,
		Result: result,
		Before: before,
		After:  l.countsLocked(now),
	})
}

func newOwnSendLedger() *ownSendLedger {
	return &ownSendLedger{
		entries: make(map[ownSendKey][]time.Time),
		ttl:     defaultOwnSendLedgerTTL,
		now:     time.Now,
	}
}

func bodyHash(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// Record inserts one occurrence for a Send panemux itself just issued,
// matchable until it expires after l.ttl. A second Record for the same
// destHost/endpoint/team/to/body adds a second, independent occurrence rather than
// overwriting the first — see ownSendLedger's own doc comment for why.
func (l *ownSendLedger) Record(destHost, endpoint, team, to, body string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := ownSendKey{DestHost: destHost, Endpoint: endpoint, Team: team, To: to, BodyHash: bodyHash(body)}
	now := l.now()
	before := l.countsLocked(now)
	l.entries[key] = append(l.entries[key], now.Add(l.ttl))
	l.emitLocked(now, key, ledgerActionRecord, ledgerNoResult, before)
}

// Consume reports whether at least one unexpired occurrence exists for the
// given send parameters. If so, it removes exactly one such occurrence (so
// two real, distinct sends with the same shape each get their own match)
// and returns true. Every already-expired occurrence encountered along the
// way is dropped too, as ordinary garbage collection, regardless of
// whether an unexpired one is also found.
func (l *ownSendLedger) Consume(destHost, endpoint, team, to, body string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := ownSendKey{DestHost: destHost, Endpoint: endpoint, Team: team, To: to, BodyHash: bodyHash(body)}

	now := l.now()
	before := l.countsLocked(now)
	matched := false
	live := make([]time.Time, 0, len(l.entries[key]))
	for _, expiry := range l.entries[key] {
		if now.After(expiry) {
			continue // expired occurrence; drop it
		}
		if !matched {
			matched = true // consume exactly this one occurrence
			continue
		}
		live = append(live, expiry)
	}
	if len(live) == 0 {
		delete(l.entries, key)
	} else {
		l.entries[key] = live
	}
	l.emitLocked(now, key, ledgerActionConsume, ledgerResultOf(matched), before)
	return matched
}

func ledgerResultOf(matched bool) string {
	if matched {
		return ledgerResultTrue
	}
	return ledgerResultFalse
}

// Forget removes exactly one occurrence that was Recorded for a Send that
// then failed, so it never actually reached the destination host. Record
// happens before the Send call, not after it succeeds, because a fast poll
// racing the Send itself must already see the occurrence once delivery
// genuinely happens — but that means a failed Send would otherwise leave a
// live, matchable occurrence for up to the full TTL with nothing behind
// it, which any pane on destHost could exploit by producing a row with
// From == SystemID and a body whose hash it happens to match. Forget
// closes that window immediately instead of waiting out the TTL.
//
// It is safe to remove any one occurrence rather than specifically the one
// this caller's own Record just added, even under concurrent send calls
// racing on the identical key: every occurrence for a key is
// interchangeable (same destHost/endpoint/team/to/bodyHash, only the expiry
// timestamp differs, and those are all within one Record-to-Forget span of
// each other). What matters is that the live count stays equal to the
// number of sends actually still in flight or delivered-but-not-yet-
// polled-back — which occurrence gets removed to reach that count doesn't
// matter. Removing the most recently added one (LIFO) is simplest to
// implement as a slice truncation.
func (l *ownSendLedger) Forget(destHost, endpoint, team, to, body string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := ownSendKey{DestHost: destHost, Endpoint: endpoint, Team: team, To: to, BodyHash: bodyHash(body)}
	now := l.now()
	before := l.countsLocked(now)
	entries := l.entries[key]
	switch {
	case len(entries) == 0:
		// Nothing recorded for this key: a no-op, but still a step the model
		// has a case for, so it is reported like any other.
	case len(entries) == 1:
		delete(l.entries, key)
	default:
		l.entries[key] = entries[:len(entries)-1]
	}
	l.emitLocked(now, key, ledgerActionForget, ledgerNoResult, before)
}
