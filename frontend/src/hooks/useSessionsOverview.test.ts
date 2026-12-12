import { act, renderHook, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useSessionsOverview } from './useSessionsOverview'
import { touchTopicsFor } from '../utils/eventTopics'
// The event stream touching a topic, as useTaskEvents does on a frame.
function touch(topic: 'tasks' | 'board' | 'sessions') {
  touchTopicsFor({ type: 'touch', epoch: 'e', seq: 1, topic })
}


describe('useSessionsOverview', () => {
  beforeEach(() => {
    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      value: 'visible',
    })
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  // A pane's change during a read may not be in its answer, so a touch during
  // the read gets one more read after it.
  it('reads once more after a touch that arrived during a read', async () => {
    let release: ((value: Response) => void) | undefined
    const answer = () => ({ ok: true, json: async () => [] }) as unknown as Response
    window.fetch = vi.fn()
      .mockImplementationOnce(() => new Promise<Response>((resolve) => { release = resolve }))
      .mockResolvedValue(answer())
    renderHook(() => useSessionsOverview())
    await act(async () => {})
    expect(window.fetch).toHaveBeenCalledTimes(1)
    await act(async () => { touch('sessions'); touch('sessions') })
    expect(window.fetch).toHaveBeenCalledTimes(1)
    await act(async () => { release?.(answer()) })
    await waitFor(() => expect(window.fetch).toHaveBeenCalledTimes(2))
  })

  it('cancels an outstanding overview when hidden and starts one fresh request on return', async () => {
    const requests: AbortSignal[] = []
    window.fetch = vi.fn((_url, init) => {
      requests.push(init!.signal as AbortSignal)
      return new Promise<Response>(() => {})
    })
    const hook = renderHook(() => useSessionsOverview())
    await act(async () => {})
    expect(requests).toHaveLength(1)
    await act(async () => {
      Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' })
      document.dispatchEvent(new Event('visibilitychange'))
    })
    expect(requests[0].aborted).toBe(true)
    await act(async () => {
      Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' })
      document.dispatchEvent(new Event('visibilitychange'))
    })
    expect(requests).toHaveLength(2)
    expect(requests[1].aborted).toBe(false)
    hook.unmount()
    expect(requests[1].aborted).toBe(true)
  })

  it('fetches sessions and indexes them by id', async () => {
    window.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve([
        { id: 'main', type: 'local', title: 'Main', state: 'connected' },
        { id: 'ops', type: 'ssh', title: 'Ops', state: 'disconnected' },
      ]),
    } as Response)

    const { result } = renderHook(() => useSessionsOverview())

    await waitFor(() => expect(result.current.main?.state).toBe('connected'))
    expect(result.current.ops?.title).toBe('Ops')
  })

  it('does not fetch while disabled', () => {
    window.fetch = vi.fn()

    renderHook(() => useSessionsOverview(false))

    expect(window.fetch).not.toHaveBeenCalled()
  })

  it('polls every 10 seconds while visible', async () => {
    vi.useFakeTimers()
    window.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve([{ id: 'main', type: 'local', title: 'Main', state: 'connected' }]),
    } as Response)

    renderHook(() => useSessionsOverview())
    await act(async () => {})

    expect(window.fetch).toHaveBeenCalledTimes(1)

    act(() => {
      touch('sessions')
    })

    await act(async () => {})
    expect(window.fetch).toHaveBeenCalledTimes(2)
  })

  it('stops polling while hidden and refetches after visibility returns', async () => {
    vi.useFakeTimers()
    window.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve([{ id: 'main', type: 'local', title: 'Main', state: 'connected' }]),
    } as Response)

    renderHook(() => useSessionsOverview())
    await act(async () => {})

    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      value: 'hidden',
    })
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'))
    })

    act(() => {
      touch('sessions')
    })
    expect(window.fetch).toHaveBeenCalledTimes(1)

    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      value: 'visible',
    })
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'))
    })

    await act(async () => {})
    expect(window.fetch).toHaveBeenCalledTimes(2)
  })

  it('keeps the previous state when the response is not ok', async () => {
    vi.useFakeTimers()
    const fetchMock = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve([{ id: 'main', type: 'local', title: 'Main', state: 'connected' }]),
      } as Response)
      .mockResolvedValueOnce({ ok: false, status: 500 } as Response)
    window.fetch = fetchMock

    const { result } = renderHook(() => useSessionsOverview())
    await act(async () => {})
    expect(result.current.main?.state).toBe('connected')

    act(() => {
      touch('sessions')
    })
    await act(async () => {})

    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(result.current.main?.state).toBe('connected')
  })
})
