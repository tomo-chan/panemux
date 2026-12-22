package api

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/session"
	"panemux/internal/taskevents"
)

func waitSignal(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal(msg)
	}
}

func TestSWRCacheCoalescesColdMisses(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cache := newSWRCache[string, string](30*time.Second, func() time.Time { return now })
	t.Cleanup(cache.Close)

	started, release := make(chan struct{}), make(chan struct{})
	var loads atomic.Int32
	var wg sync.WaitGroup
	results := make([]string, 3)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			v, ok := cache.GetOrLoad(context.Background(), "k", nil,
				func(context.Context, string, bool) (string, bool) {
					if loads.Add(1) == 1 {
						close(started)
					}
					<-release
					return "v1", true
				})
			assert.True(t, ok)
			results[i] = v
		}(i)
	}
	waitSignal(t, started, "cold-miss load did not start")
	close(release)
	wg.Wait()
	assert.Equal(t, int32(1), loads.Load(), "concurrent cold misses must coalesce")
	assert.Equal(t, []string{"v1", "v1", "v1"}, results)
}

func TestSWRCacheServesStaleImmediatelyAndCoalescesRefreshes(t *testing.T) {
	var nowMu sync.Mutex
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cache := newSWRCache[string, string](30*time.Second, func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	})
	t.Cleanup(cache.Close)
	cache.Set("k", "v1")

	nowMu.Lock()
	now = now.Add(31 * time.Second)
	nowMu.Unlock()

	bgStarted, bgRelease := make(chan struct{}), make(chan struct{})
	var bgLoads atomic.Int32
	for range 3 {
		v, ok := cache.GetOrLoad(context.Background(), "k", nil,
			func(_ context.Context, prev string, hasPrev bool) (string, bool) {
				assert.True(t, hasPrev)
				assert.Equal(t, "v1", prev)
				if bgLoads.Add(1) == 1 {
					close(bgStarted)
				}
				<-bgRelease
				return "v2", true
			})
		require.True(t, ok)
		assert.Equal(t, "v1", v, "stale entry must be served immediately")
	}
	waitSignal(t, bgStarted, "background SWR refresh did not start")
	close(bgRelease)
	cache.Wait()
	assert.Equal(t, int32(1), bgLoads.Load(), "concurrent stale hits must trigger only one background refresh")

	v, ok := cache.GetOrLoad(context.Background(), "k", nil, func(context.Context, string, bool) (string, bool) {
		t.Fatal("fresh entry must not call load")
		return "", false
	})
	require.True(t, ok)
	assert.Equal(t, "v2", v)
}

func TestSWRCacheDeleteInvalidatesInFlightAndPreventsLeakAcrossRecreate(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cache := newSWRCache[string, string](30*time.Second, func() time.Time { return now })
	t.Cleanup(cache.Close)

	oldStarted, oldRelease := make(chan struct{}), make(chan struct{})
	oldDone := make(chan struct{})
	go func() {
		defer close(oldDone)
		cache.GetOrLoad(context.Background(), "pane-1", nil, func(context.Context, string, bool) (string, bool) {
			close(oldStarted)
			<-oldRelease
			return "old-session", true
		})
	}()
	waitSignal(t, oldStarted, "initial in-flight load did not start")

	cache.Delete("pane-1")

	// A recreated session with the same key must not ride along on the old
	// session's in-flight load.
	got, ok := cache.GetOrLoad(context.Background(), "pane-1", nil, func(context.Context, string, bool) (string, bool) {
		return "new-session", true
	})
	require.True(t, ok)
	assert.Equal(t, "new-session", got)

	close(oldRelease)
	<-oldDone
	cache.Wait()

	// The old session's late completion must not overwrite the new session's entry.
	got, ok = cache.GetOrLoad(context.Background(), "pane-1", nil, func(context.Context, string, bool) (string, bool) {
		t.Fatal("new session entry must stay fresh")
		return "", false
	})
	require.True(t, ok)
	assert.Equal(t, "new-session", got)
}

func TestSWRCacheAcceptRetriesAfterWeakerInFlightLoad(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cache := newSWRCache[string, taskGitCacheEntry](30*time.Second, func() time.Time { return now })
	t.Cleanup(cache.Close)

	weakStarted, weakRelease := make(chan struct{}), make(chan struct{})
	weakDone := make(chan struct{})
	go func() {
		defer close(weakDone)
		cache.GetOrLoad(context.Background(), "repo", func(e taskGitCacheEntry) bool { return true },
			func(context.Context, taskGitCacheEntry, bool) (taskGitCacheEntry, bool) {
				close(weakStarted)
				<-weakRelease
				return taskGitCacheEntry{info: &taskGitInfo{Branch: "main"}, withPR: false}, true
			})
	}()
	waitSignal(t, weakStarted, "weaker in-flight load did not start")

	type richResult struct {
		val taskGitCacheEntry
		ok  bool
	}
	richDone := make(chan richResult, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		v, ok := cache.GetOrLoad(ctx, "repo", func(e taskGitCacheEntry) bool { return e.withPR },
			func(context.Context, taskGitCacheEntry, bool) (taskGitCacheEntry, bool) {
				return taskGitCacheEntry{info: &taskGitInfo{Branch: "main", PRNumber: 42}, withPR: true}, true
			})
		richDone <- richResult{val: v, ok: ok}
	}()

	close(weakRelease)
	<-weakDone
	res := <-richDone
	require.True(t, res.ok)
	assert.True(t, res.val.withPR, "caller requiring PR metadata must not accept weaker in-flight result")
	assert.Equal(t, 42, res.val.info.PRNumber)
}

func TestSWRCacheWaiterHonorsCancellationAndLeaderCancelDoesNotBreakWaiter(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cache := newSWRCache[string, string](30*time.Second, func() time.Time { return now })
	t.Cleanup(cache.Close)

	started := make(chan struct{})
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderDone := make(chan bool, 1)
	go func() {
		_, ok := cache.GetOrLoad(leaderCtx, "k", nil, func(ctx context.Context, _ string, _ bool) (string, bool) {
			close(started)
			<-ctx.Done()
			return "", false
		})
		leaderDone <- ok
	}()
	waitSignal(t, started, "leader load did not start")

	// A waiter with a short timeout aborts without starting a second load.
	shortCtx, cancelShort := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelShort()
	_, ok := cache.GetOrLoad(shortCtx, "k", nil, func(context.Context, string, bool) (string, bool) {
		t.Fatal("waiter must not start a second load")
		return "", false
	})
	assert.False(t, ok)

	// Canceling the leader lets a healthy waiter retry with its own context.
	type waiterResult struct {
		val string
		ok  bool
	}
	waiterDone := make(chan waiterResult, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		v, ok := cache.GetOrLoad(ctx, "k", nil, func(context.Context, string, bool) (string, bool) {
			return "v1", true
		})
		waiterDone <- waiterResult{val: v, ok: ok}
	}()
	cancelLeader()
	assert.False(t, <-leaderDone)
	waiterRes := <-waiterDone
	require.True(t, waiterRes.ok)
	assert.Equal(t, "v1", waiterRes.val)
}

func TestSWRCacheTransientFailureDoesNotPoisonCache(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cache := newSWRCache[string, string](30*time.Second, func() time.Time { return now })
	t.Cleanup(cache.Close)

	started, release := make(chan struct{}), make(chan struct{})
	var loads atomic.Int32
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok := cache.GetOrLoad(context.Background(), "k", nil,
				func(context.Context, string, bool) (string, bool) {
					if loads.Add(1) == 1 {
						close(started)
					}
					<-release
					return "transient-error", false
				})
			assert.False(t, ok)
		}()
	}
	waitSignal(t, started, "transient-error load did not start")
	// Give followers a brief window to join the in-flight call before failing.
	time.Sleep(15 * time.Millisecond)
	close(release)
	wg.Wait()
	assert.Equal(t, int32(1), loads.Load(), "followers must not cascade-retry on a shared transient error")
	assert.False(t, cache.Has("k"), "uncacheable failure must not populate the cache")
}

func TestSWRCacheClosedCanceledAndSetInvalidatesInFlight(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cache := newSWRCache[string, string](30*time.Second, func() time.Time { return now })
	t.Cleanup(cache.Close)

	// Already-canceled context returns immediately without invoking load.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, ok := cache.GetOrLoad(canceledCtx, "k", nil, func(context.Context, string, bool) (string, bool) {
		t.Fatal("pre-canceled context must not invoke load")
		return "", false
	})
	assert.False(t, ok)

	// Set invalidates an in-flight load so its late completion does not overwrite Set.
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		cache.GetOrLoad(context.Background(), "set-key", nil, func(context.Context, string, bool) (string, bool) {
			close(started)
			<-release
			return "stale-flight", true
		})
	}()
	waitSignal(t, started, "Set-invalidation load did not start")
	cache.Set("set-key", "authoritative")
	close(release)
	<-done
	cache.Wait()
	got, ok := cache.GetOrLoad(context.Background(), "set-key", nil, func(context.Context, string, bool) (string, bool) {
		t.Fatal("Set value must remain fresh")
		return "", false
	})
	require.True(t, ok)
	assert.Equal(t, "authoritative", got)

	// After Close, cold misses return false without starting a load.
	cache.Close()
	_, ok = cache.GetOrLoad(context.Background(), "after-close", nil, func(context.Context, string, bool) (string, bool) {
		t.Fatal("closed cache must not start a new load")
		return "", false
	})
	assert.False(t, ok)
}

// A load that stores a different value tells its readers, so an answer a
// background refresh computed after the read that started it is not lost;
// a load that finds the same value, or fails, says nothing.
func TestSWRCacheReportsAStoredChange(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cache := newSWRCache[string, []string](30*time.Second, func() time.Time { return now })
	t.Cleanup(cache.Close)
	var changed []string
	var replaced []bool
	cache.onChange = func(key string, r bool) { changed, replaced = append(changed, key), append(replaced, r) }
	refresh := func(val []string, ok bool) {
		now = now.Add(31 * time.Second)
		cache.ReadOrRefresh("k", func(context.Context, []string, bool) ([]string, bool) { return val, ok })
		cache.Wait()
	}

	refresh([]string{"main"}, true)
	assert.Equal(t, []string{"k"}, changed, "a first value is a change")
	refresh([]string{"main"}, true)
	assert.Equal(t, []string{"k"}, changed, "the same value again is not")
	refresh(nil, false)
	assert.Equal(t, []string{"k"}, changed, "a failed load stores nothing")
	refresh([]string{"topic"}, true)
	assert.Equal(t, []string{"k", "k"}, changed)
	assert.Equal(t, []bool{false, true}, replaced, "only the first value replaced nothing")
}

func TestGitInfoCacheChangeTouchesSessions(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())
	var got []taskevents.Topic
	h.SetTouch(func(topic taskevents.Topic) { got = append(got, topic) })
	h.gitInfoCache.ReadOrRefresh("pane", func(context.Context, gitInfoResponse, bool) (gitInfoResponse, bool) {
		return gitInfoResponse{IsGit: true, Branch: "topic"}, true
	})
	h.gitInfoCache.Wait()
	assert.Equal(t, []taskevents.Topic{taskevents.TopicSessions}, got)
}

// A task's Git context served stale and refreshed behind the read (a PR
// opened since) touches the task list; the first load, which /api/tasks
// waits for, and a refresh that finds the same answer, do not.
func TestTaskGitCacheRefreshTouchesTasks(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())
	t.Cleanup(h.Close)
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	h.nowFn = func() time.Time { return now }
	var got []taskevents.Topic
	h.SetTouch(func(topic taskevents.Topic) { got = append(got, topic) })
	read := func(pr string) {
		h.taskGitCache.GetOrLoad(context.Background(), "k", nil,
			func(context.Context, taskGitCacheEntry, bool) (taskGitCacheEntry, bool) {
				return taskGitCacheEntry{info: &taskGitInfo{Branch: pr}}, true
			})
		h.taskGitCache.Wait()
	}

	read("main")
	assert.Empty(t, got, "the first load is waited for")
	now = now.Add(gitInfoCacheTTL + time.Second)
	read("main")
	assert.Empty(t, got, "the same answer again")
	now = now.Add(gitInfoCacheTTL + time.Second)
	read("topic")
	assert.Equal(t, []taskevents.Topic{taskevents.TopicTasks}, got)
}
