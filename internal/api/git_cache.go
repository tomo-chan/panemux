package api

import (
	"context"
	"reflect"
	"sync"
	"time"
)

// swrCache serves cached values without blocking callers on slow remote SSH
// lookups once a key has been populated:
//   - Fresh hits return immediately.
//   - Stale hits return the previous value immediately and trigger at most one
//     background refresh per key (singleflight).
//   - Cold misses (or entries rejected by accept, e.g. when a caller needs PR
//     metadata that a stopped-only entry omitted) coalesce concurrent callers
//     into one in-flight load.
//   - Delete and Set invalidate any matching in-flight call so stale results
//     never repopulate or leak across recreated sessions.
//
// See docs/decisions/ssh-performance.md (issue #538).
type swrCache[K comparable, V any] struct {
	nowFn func() time.Time
	// onChange, when set, runs after a load stores a value different from
	// the one it replaces, outside the lock: a refresh that finishes after
	// the read that started it is otherwise never seen. replaced says the
	// key held a value before, which a cold load's waiting reader did not.
	onChange func(key K, replaced bool)
	bgCtx    context.Context
	bgCancel context.CancelFunc
	entries  map[K]swrEntry[V]
	inFlight map[K]*swrCall[V]
	ttl      time.Duration
	bg       sync.WaitGroup
	mu       sync.Mutex
	closed   bool
}

type swrEntry[V any] struct {
	expiresAt time.Time
	val       V
}

type swrCall[V any] struct {
	done        chan struct{}
	val         V
	ok          bool
	canceled    bool
	invalidated bool
}

func newSWRCache[K comparable, V any](ttl time.Duration, nowFn func() time.Time) *swrCache[K, V] {
	//nolint:gosec // bgCancel is stored on swrCache and invoked by Close()
	bgCtx, bgCancel := context.WithCancel(context.Background())
	return &swrCache[K, V]{
		nowFn:    nowFn,
		bgCtx:    bgCtx,
		bgCancel: bgCancel,
		ttl:      ttl,
		entries:  make(map[K]swrEntry[V]),
		inFlight: make(map[K]*swrCall[V]),
	}
}

// GetOrLoad returns a cached value or runs load once across concurrent callers.
// When accept is non-nil and returns false for a cached or in-flight value,
// the caller triggers a fresh load rather than accepting the insufficient entry.
// load receives the previous cached entry (if any) so background SWR refreshes
// can preserve richer flags such as withPR.
func (c *swrCache[K, V]) GetOrLoad(
	ctx context.Context,
	key K,
	accept func(V) bool,
	load func(ctx context.Context, prev V, hasPrev bool) (V, bool),
) (V, bool) {
	for {
		if err := ctx.Err(); err != nil {
			var zero V
			return zero, false
		}
		val, call, hit, started := c.lookupOrStart(ctx, key, accept, load)
		if hit {
			return val, true
		}
		if call == nil {
			var zero V
			return zero, false
		}
		select {
		case <-call.done:
			if call.ok && (accept == nil || accept(call.val)) {
				return call.val, true
			}
			// Never spin when the load we started ourselves failed or did not
			// satisfy accept. Followers only retry when the leader's result was
			// weaker than accept, canceled by the leader's context, or
			// invalidated by Delete/Set — not on a shared transient error.
			if started {
				return call.val, false
			}
			// Reaching here with call.ok == true means accept != nil && !accept(call.val).
			if !call.ok && !call.canceled && !call.invalidated {
				return call.val, false
			}
		case <-ctx.Done():
			var zero V
			return zero, false
		}
	}
}

func (c *swrCache[K, V]) lookupOrStart(
	ctx context.Context,
	key K,
	accept func(V) bool,
	load func(ctx context.Context, prev V, hasPrev bool) (V, bool),
) (val V, call *swrCall[V], hit, started bool) {
	now := c.nowFn()
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.entries[key]; ok && (accept == nil || accept(entry.val)) {
		if !now.After(entry.expiresAt) {
			return entry.val, nil, true, false
		}
		// Stale hit: return immediately and coalesce one background refresh.
		if !c.closed {
			c.startLoadLocked(c.bgCtx, key, entry.val, true, load)
		}
		return entry.val, nil, true, false
	}
	if existing, ok := c.inFlight[key]; ok {
		return val, existing, false, false
	}
	if c.closed {
		return val, nil, false, false
	}
	prev, hasPrev := c.entries[key]
	return val, c.startLoadLocked(ctx, key, prev.val, hasPrev, load), false, true
}

func (c *swrCache[K, V]) startLoadLocked(
	loadCtx context.Context,
	key K,
	prev V,
	hasPrev bool,
	load func(ctx context.Context, prev V, hasPrev bool) (V, bool),
) *swrCall[V] {
	if existing, running := c.inFlight[key]; running {
		return existing
	}
	call := &swrCall[V]{done: make(chan struct{})}
	c.inFlight[key] = call
	c.bg.Add(1)
	go func() {
		defer c.bg.Done()
		var (
			val V
			ok  bool
		)
		defer func() {
			c.finishCall(key, call, val, ok, loadCtx.Err() != nil)
		}()
		val, ok = load(loadCtx, prev, hasPrev)
	}()
	return call
}

func (c *swrCache[K, V]) finishCall(key K, call *swrCall[V], val V, ok, canceled bool) {
	c.mu.Lock()
	call.val, call.ok, call.canceled = val, ok, canceled
	changed, replaced := false, false
	if ok && !call.invalidated && !c.closed {
		prev, had := c.entries[key]
		changed, replaced = !had || !reflect.DeepEqual(prev.val, val), had
		c.entries[key] = swrEntry[V]{val: val, expiresAt: c.nowFn().Add(c.ttl)}
	}
	if c.inFlight[key] == call {
		delete(c.inFlight, key)
	}
	onChange := c.onChange
	c.mu.Unlock()
	close(call.done)
	if changed && onChange != nil {
		onChange(key, replaced)
	}
}

func (c *swrCache[K, V]) Set(key K, val V) {
	c.mu.Lock()
	if call, ok := c.inFlight[key]; ok {
		call.invalidated = true
		delete(c.inFlight, key)
	}
	c.entries[key] = swrEntry[V]{val: val, expiresAt: c.nowFn().Add(c.ttl)}
	c.mu.Unlock()
}

func (c *swrCache[K, V]) Has(key K) bool {
	c.mu.Lock()
	_, ok := c.entries[key]
	c.mu.Unlock()
	return ok
}

// ReadOrRefresh never waits, including on a cold miss. Background loads use
// the same singleflight and invalidation guard as individual Git requests.
func (c *swrCache[K, V]) ReadOrRefresh(
	key K, load func(context.Context, V, bool) (V, bool),
) (V, bool) {
	val, _, hit, _ := c.lookupOrStart(c.bgCtx, key, nil, load)
	return val, hit
}

func (c *swrCache[K, V]) Delete(key K) {
	c.mu.Lock()
	if call, ok := c.inFlight[key]; ok {
		call.invalidated = true
		delete(c.inFlight, key)
	}
	delete(c.entries, key)
	c.mu.Unlock()
}

// Wait blocks until all in-flight loads have completed.
func (c *swrCache[K, V]) Wait() {
	c.bg.Wait()
}

// Close cancels background refreshes and waits for all in-flight loads to exit.
func (c *swrCache[K, V]) Close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.bgCancel()
	c.bg.Wait()
}
