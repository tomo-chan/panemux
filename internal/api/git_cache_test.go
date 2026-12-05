package api

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSWRCacheServesStaleImmediatelyAndCoalescesRefreshes(t *testing.T) {
	var nowMu sync.Mutex
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cache := newSWRCache[string, string](30*time.Second, func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	})

	// Cold miss coalesces concurrent callers into a single load.
	started := make(chan struct{})
	release := make(chan struct{})
	var loads atomic.Int32
	var wg sync.WaitGroup
	results := make([]string, 3)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			v, ok := cache.GetOrLoad(context.Background(), "k", nil, func(context.Context) (string, bool) {
				if loads.Add(1) == 1 {
					close(started)
				}
				<-release
				return "v1", true
			})
			require.True(t, ok)
			results[i] = v
		}(i)
	}
	<-started
	close(release)
	wg.Wait()
	assert.Equal(t, int32(1), loads.Load(), "concurrent cold misses must coalesce")
	assert.Equal(t, []string{"v1", "v1", "v1"}, results)

	// Stale hit returns immediately without blocking on a slow refresh, and
	// coalesces multiple stale readers into one background refresh.
	nowMu.Lock()
	now = now.Add(31 * time.Second)
	nowMu.Unlock()

	bgStarted := make(chan struct{})
	bgRelease := make(chan struct{})
	var bgLoads atomic.Int32
	for range 3 {
		v, ok := cache.GetOrLoad(context.Background(), "k", nil, func(context.Context) (string, bool) {
			if bgLoads.Add(1) == 1 {
				close(bgStarted)
			}
			<-bgRelease
			return "v2", true
		})
		require.True(t, ok)
		assert.Equal(t, "v1", v, "stale entry must be served immediately")
	}
	<-bgStarted
	close(bgRelease)
	cache.Wait()
	assert.Equal(t, int32(1), bgLoads.Load(), "concurrent stale hits must trigger only one background refresh")

	// Fresh entry now holds the refreshed value.
	v, ok := cache.GetOrLoad(context.Background(), "k", nil, func(context.Context) (string, bool) {
		t.Fatal("fresh entry must not call load")
		return "", false
	})
	require.True(t, ok)
	assert.Equal(t, "v2", v)
}

func TestSWRCacheDeletePreventsInFlightRefreshFromRepopulating(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cache := newSWRCache[string, string](30*time.Second, func() time.Time { return now })
	cache.Set("pane-1", "old")
	now = now.Add(31 * time.Second)

	started := make(chan struct{})
	release := make(chan struct{})
	v, ok := cache.GetOrLoad(context.Background(), "pane-1", nil, func(context.Context) (string, bool) {
		close(started)
		<-release
		return "stale-writeback", true
	})
	require.True(t, ok)
	assert.Equal(t, "old", v)

	<-started
	cache.Delete("pane-1")
	close(release)
	cache.Wait()
	assert.False(t, cache.Has("pane-1"), "deleted key must not be repopulated by an older in-flight refresh")
}

func TestSWRCacheWaiterHonorsContextCancellation(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cache := newSWRCache[string, string](30*time.Second, func() time.Time { return now })

	started := make(chan struct{})
	release := make(chan struct{})
	leaderDone := make(chan struct{})
	go func() {
		defer close(leaderDone)
		cache.GetOrLoad(context.Background(), "k", nil, func(context.Context) (string, bool) {
			close(started)
			<-release
			return "v1", true
		})
	}()
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, ok := cache.GetOrLoad(ctx, "k", nil, func(context.Context) (string, bool) {
		t.Fatal("waiter must not start a second load")
		return "", false
	})
	assert.False(t, ok)

	close(release)
	<-leaderDone
}
