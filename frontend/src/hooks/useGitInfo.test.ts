import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { __resetGitInfoCacheForTests, acceptOverviewGitInfo, getGitInfoRevision, useGitInfo, useGitInfoSnapshotMap } from './useGitInfo'
import { useSessionsOverview } from './useSessionsOverview'
import { touchTopicsFor } from '../utils/eventTopics'

beforeEach(() => {
  vi.useFakeTimers()
  Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' })
})
afterEach(() => {
  __resetGitInfoCacheForTests()
  vi.useRealTimers()
  vi.restoreAllMocks()
})
function overview() {
  return { ok: true, json: async () => [
    { id: 'a', type: 'local', title: 'A', state: 'connected', git_info: { is_git: true, branch: 'topic' } },
    { id: 'b', type: 'local', title: 'B', state: 'connected', git_info: { is_git: false } },
  ] } as Response
}
it('updates multiple panes from one overview request and excludes background panes', async () => {
  window.fetch = vi.fn(async () => overview())
  const panes = renderHook(() => ({ a: useGitInfo('a'), b: useGitInfo('b', false) }))
  const owner = renderHook(() => useSessionsOverview())
  await act(async () => {})
  expect(window.fetch).toHaveBeenCalledTimes(1)
  expect(window.fetch).toHaveBeenCalledWith('/api/sessions?git_info=a', { signal: expect.any(AbortSignal) })
  expect(panes.result.current.a.gitInfo.branch).toBe('topic')
  expect(panes.result.current.b.gitInfo.is_git).toBe(false)
  await act(async () => { touchTopicsFor({ type: 'touch', epoch: 'e', seq: 1, topic: 'sessions' }) })
  expect(window.fetch).toHaveBeenCalledTimes(2)
  owner.unmount()
})
it('pauses all metadata polling when hidden and refreshes once on return', async () => {
  window.fetch = vi.fn(async () => overview())
  renderHook(() => { useGitInfo('a'); useGitInfo('b'); useSessionsOverview() })
  await act(async () => {})
  expect(window.fetch).toHaveBeenCalledTimes(1)
  await act(async () => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  await act(async () => { vi.advanceTimersByTime(30000) })
  expect(window.fetch).toHaveBeenCalledTimes(1)
  await act(async () => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  expect(window.fetch).toHaveBeenCalledTimes(2)
})
it('reads the overview again on a slow fallback timer while a pane header is shown', async () => {
  // A plain shell pane gets no touch when its branch changes, so without this
  // a branch read before `git checkout` finished would stay on the header.
  window.fetch = vi.fn(async () => overview())
  renderHook(() => { useGitInfo('a'); useSessionsOverview() })
  await act(async () => {})
  expect(window.fetch).toHaveBeenCalledTimes(1)
  await act(async () => { vi.advanceTimersByTime(9999) })
  expect(window.fetch).toHaveBeenCalledTimes(1)
  await act(async () => { vi.advanceTimersByTime(1) })
  expect(window.fetch).toHaveBeenCalledTimes(2)
})
it('runs no fallback timer when no pane header is shown', async () => {
  window.fetch = vi.fn(async () => overview())
  renderHook(() => { useGitInfo('a', false); useSessionsOverview() })
  await act(async () => {})
  await act(async () => { vi.advanceTimersByTime(30000) })
  expect(window.fetch).toHaveBeenCalledTimes(1)
})
it('keeps the individual endpoint for explicit refresh and shares its result', async () => {
  let resolve!: (value: unknown) => void
  window.fetch = vi.fn(() => new Promise<Response>((done) => { resolve = done as typeof resolve }))
  const first = renderHook(() => useGitInfo('a'))
  const second = renderHook(() => useGitInfo('a'))
  const map = renderHook(() => useGitInfoSnapshotMap(['a']))
  expect(window.fetch).not.toHaveBeenCalled()
  await act(async () => {
    const one = first.result.current.refreshNow()
    const two = second.result.current.refreshNow()
    resolve({ ok: true, json: async () => ({ is_git: true, branch: 'manual' }) })
    await Promise.all([one, two])
  })
  expect(window.fetch).toHaveBeenCalledTimes(1)
  expect(window.fetch).toHaveBeenCalledWith('/api/sessions/a/git-info')
  expect(second.result.current.gitInfo.branch).toBe('manual')
  expect(map.result.current.a.branch).toBe('manual')
  await act(async () => { await first.result.current.refreshIfStale() })
  expect(window.fetch).toHaveBeenCalledTimes(1)
})
it('retains previous metadata on a failed explicit refresh and switches session subscriptions', async () => {
  window.fetch = vi.fn().mockResolvedValueOnce({ ok: true, json: async () => ({ is_git: true, branch: 'saved' }) })
    .mockRejectedValueOnce(new Error('offline'))
  const hook = renderHook(({ id }) => useGitInfo(id), { initialProps: { id: 'a' } })
  await act(async () => { await hook.result.current.refreshNow() })
  await act(async () => { await hook.result.current.refreshNow() })
  expect(hook.result.current.gitInfo.branch).toBe('saved')
  const refreshA = hook.result.current.refreshNow
  hook.rerender({ id: 'b' })
  expect(hook.result.current.gitInfo.is_git).toBe(false)
  act(() => { acceptOverviewGitInfo('a', { is_git: true, branch: 'old-a' }, getGitInfoRevision()) })
  expect(hook.result.current.gitInfo.is_git).toBe(false)
  act(() => { acceptOverviewGitInfo('b', { is_git: true, branch: 'new-b' }, getGitInfoRevision()) })
  expect(hook.result.current.gitInfo.branch).toBe('new-b')
  vi.mocked(window.fetch).mockResolvedValueOnce({ ok: true, json: async () => ({ is_git: true, branch: 'late-a' }) } as Response)
  await act(async () => { await refreshA() })
  expect(hook.result.current.gitInfo.branch).toBe('new-b')
})

it('does not let an older overview overwrite a completed manual refresh', async () => {
  let finishOverview!: (value: Response) => void
  window.fetch = vi.fn((url) => String(url).endsWith('/git-info')
    ? Promise.resolve({ ok: true, json: async () => ({ is_git: true, branch: 'manual' }) } as Response)
    : new Promise<Response>((resolve) => { finishOverview = resolve }))
  const pane = renderHook(() => useGitInfo('a'))
  renderHook(() => useSessionsOverview())
  await act(async () => {})
  await act(async () => { await pane.result.current.refreshNow() })
  await act(async () => { finishOverview(overview()) })
  expect(pane.result.current.gitInfo.branch).toBe('manual')
  expect(window.fetch).toHaveBeenCalledTimes(2)
})

it('retries a missing selected Git result once shortly after a cold overview', async () => {
 window.fetch = vi.fn().mockResolvedValueOnce({ok:true,json:async()=>[
  {id:'a',type:'local',title:'A',state:'connected'},
 ]}).mockResolvedValue(overview())
 const pane=renderHook(()=>useGitInfo('a'))
 renderHook(()=>useSessionsOverview())
 await act(async()=>{})
 expect(pane.result.current.gitInfo.is_git).toBe(false)
 await act(async()=>{vi.advanceTimersByTime(500)})
 expect(window.fetch).toHaveBeenCalledTimes(2)
 expect(pane.result.current.gitInfo.branch).toBe('topic')
 await act(async()=>{vi.advanceTimersByTime(500)})
 expect(window.fetch).toHaveBeenCalledTimes(2)
})
