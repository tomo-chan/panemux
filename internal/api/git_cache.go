package api

import (
	"context"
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
//
// See docs/decisions/ssh-performance.md (issue #538).
type swrCache[K comparable, V any] struct {
	nowFn    func() time.Time
	entries  map[K]swrEntry[V]
	inFlight map[K]*swrCall[V]
	deleted  map[K]uint64
	ttl      time.Duration
	gen      uint64
	bg       sync.WaitGroup
	mu       sync.Mutex
}

type swrEntry[V any] struct {
	expiresAt time.Time
	val       V
}

type swrCall[V any] struct {
	done chan struct{}
	val  V
	gen  uint64
	ok   bool
}

func newSWRCache[K comparable, V any](ttl time.Duration, nowFn func() time.Time) *swrCache[K, V] {
	return &swrCache[K, V]{
		nowFn:    nowFn,
		ttl:      ttl,
		entries:  make(map[K]swrEntry[V]),
		inFlight: make(map[K]*swrCall[V]),
		deleted:  make(map[K]uint64),
	}
}

// GetOrLoad returns a cached value or runs load(ctx) once across concurrent
// callers. When accept is non-nil and returns false for a cached value, the
// entry is treated as a miss so callers requiring richer data (e.g. withPR)
// still refresh synchronously.
func (c *swrCache[K, V]) GetOrLoad(
	ctx context.Context,
	key K,
	accept func(V) bool,
	load func(context.Context) (V, bool),
) (V, bool) {
	now := c.nowFn()
	c.mu.Lock()
	if entry, ok := c.entries[key]; ok && (accept == nil || accept(entry.val)) {
		if !now.After(entry.expiresAt) {
			c.mu.Unlock()
			return entry.val, true
		}
		// Stale hit: return immediately and coalesce one background refresh.
		c.startBackgroundLocked(key, load)
		c.mu.Unlock()
		return entry.val, true
	}
	if call, ok := c.inFlight[key]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.val, call.ok
		case <-ctx.Done():
			var zero V
			return zero, false
		}
	}
	c.gen++
	call := &swrCall[V]{done: make(chan struct{}), gen: c.gen}
	c.inFlight[key] = call
	c.mu.Unlock()

	val, ok := load(ctx)
	c.finishCall(key, call, val, ok)
	return val, ok
}

func (c *swrCache[K, V]) startBackgroundLocked(key K, load func(context.Context) (V, bool)) {
	if _, running := c.inFlight[key]; running {
		return
	}
	c.gen++
	call := &swrCall[V]{done: make(chan struct{}), gen: c.gen}
	c.inFlight[key] = call
	c.bg.Add(1)
	go func() {
		defer c.bg.Done()
		val, ok := load(context.Background())
		c.finishCall(key, call, val, ok)
	}()
}

func (c *swrCache[K, V]) finishCall(key K, call *swrCall[V], val V, ok bool) {
	call.val, call.ok = val, ok
	c.mu.Lock()
	if ok && c.deleted[key] < call.gen {
		c.entries[key] = swrEntry[V]{val: val, expiresAt: c.nowFn().Add(c.ttl)}
	}
	if c.inFlight[key] == call {
		delete(c.inFlight, key)
	}
	c.mu.Unlock()
	close(call.done)
}

func (c *swrCache[K, V]) Set(key K, val V) {
	c.mu.Lock()
	c.entries[key] = swrEntry[V]{val: val, expiresAt: c.nowFn().Add(c.ttl)}
	c.mu.Unlock()
}

func (c *swrCache[K, V]) Has(key K) bool {
	c.mu.Lock()
	_, ok := c.entries[key]
	c.mu.Unlock()
	return ok
}

func (c *swrCache[K, V]) Delete(key K) {
	c.mu.Lock()
	c.gen++
	c.deleted[key] = c.gen
	delete(c.entries, key)
	c.mu.Unlock()
}

// Wait blocks until all background SWR refreshes have completed.
func (c *swrCache[K, V]) Wait() {
	c.bg.Wait()
}
