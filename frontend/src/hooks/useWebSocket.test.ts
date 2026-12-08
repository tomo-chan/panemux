import { renderHook, act } from '@testing-library/react'
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { useWebSocket } from './useWebSocket'

// MockWebSocket must replicate the static constants so useWebSocket's
// `wsRef.current?.readyState === WebSocket.OPEN` comparison works.
class MockWebSocket {
  static readonly CONNECTING = 0
  static readonly OPEN = 1
  static readonly CLOSING = 2
  static readonly CLOSED = 3

  static instances: MockWebSocket[] = []
  onopen: (() => void) | null = null
  onmessage: ((e: { data: unknown }) => void) | null = null
  onclose: (() => void) | null = null
  onerror: (() => void) | null = null
  bufferedAmount = 0
  readyState = MockWebSocket.OPEN
  binaryType = 'blob'
  url: string
  sent: unknown[] = []

  constructor(url: string) {
    this.url = url
    MockWebSocket.instances.push(this)
  }

  send(data: unknown) {
    this.sent.push(data)
  }

  close() {
    this.readyState = MockWebSocket.CLOSED
    this.onclose?.()
  }

  simulateOpen() {
    this.readyState = MockWebSocket.OPEN
    this.onopen?.()
  }

  simulateClose() {
    this.readyState = MockWebSocket.CLOSED
    this.onclose?.()
  }

  simulateMessage(data: string | ArrayBuffer) {
    this.onmessage?.({ data })
  }
}

describe('useWebSocket', () => {
  let originalWebSocket: typeof WebSocket

  beforeEach(() => {
    originalWebSocket = window.WebSocket
    MockWebSocket.instances = []
    window.WebSocket = MockWebSocket as unknown as typeof WebSocket
    vi.useFakeTimers()
  })

  afterEach(() => {
    window.WebSocket = originalWebSocket
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('creates a WebSocket connection on mount', () => {
    const onMessage = vi.fn()
    renderHook(() => useWebSocket('ws://localhost/ws/s1', { onMessage }))
    expect(MockWebSocket.instances).toHaveLength(1)
    expect(MockWebSocket.instances[0].url).toBe('ws://localhost/ws/s1')
  })

  it('calls onOpen when connection opens', () => {
    const onMessage = vi.fn()
    const onOpen = vi.fn()
    renderHook(() => useWebSocket('ws://localhost/ws/s1', { onMessage, onOpen }))
    act(() => MockWebSocket.instances[0].simulateOpen())
    expect(onOpen).toHaveBeenCalledOnce()
  })

  it('calls onClose when connection closes', () => {
    const onMessage = vi.fn()
    const onClose = vi.fn()
    renderHook(() => useWebSocket('ws://localhost/ws/s1', { onMessage, onClose }))
    act(() => MockWebSocket.instances[0].simulateOpen())
    act(() => MockWebSocket.instances[0].simulateClose())
    expect(onClose).toHaveBeenCalledOnce()
  })

  it('sends data when connection is open', () => {
    const onMessage = vi.fn()
    const { result } = renderHook(() =>
      useWebSocket('ws://localhost/ws/s1', { onMessage })
    )
    act(() => MockWebSocket.instances[0].simulateOpen())
    act(() => result.current.send('hello'))
    expect(MockWebSocket.instances[0].sent).toContain('hello')
  })

  it('reconnects after disconnect', () => {
    const onMessage = vi.fn()
    renderHook(() =>
      useWebSocket('ws://localhost/ws/s1', { onMessage, reconnectDelay: 100 })
    )
    act(() => MockWebSocket.instances[0].simulateOpen())
    act(() => MockWebSocket.instances[0].simulateClose())
    expect(MockWebSocket.instances).toHaveLength(1)
    act(() => vi.advanceTimersByTime(200))
    expect(MockWebSocket.instances).toHaveLength(2)
  })

  it('passes valid text messages to onMessage handler', () => {
    const onMessage = vi.fn()
    renderHook(() => useWebSocket('ws://localhost/ws/s1', { onMessage }))
    act(() => MockWebSocket.instances[0].simulateOpen())
    act(() =>
      MockWebSocket.instances[0].simulateMessage(
        JSON.stringify({ type: 'status', state: 'connected' })
      )
    )
    expect(onMessage).toHaveBeenCalledOnce()
  })

  it('ignores invalid text messages', () => {
    const onMessage = vi.fn()
    renderHook(() => useWebSocket('ws://localhost/ws/s1', { onMessage }))
    act(() => MockWebSocket.instances[0].simulateOpen())
    act(() => MockWebSocket.instances[0].simulateMessage('not json at all'))
    act(() =>
      MockWebSocket.instances[0].simulateMessage(
        JSON.stringify({ type: 'unknown_type' })
      )
    )
    expect(onMessage).not.toHaveBeenCalled()
  })

  it('closes connection when onerror fires', () => {
    const onMessage = vi.fn()
    renderHook(() => useWebSocket('ws://localhost/ws/s1', { onMessage }))
    act(() => MockWebSocket.instances[0].simulateOpen())
    act(() => MockWebSocket.instances[0].onerror?.())
    expect(MockWebSocket.instances[0].readyState).toBe(MockWebSocket.CLOSED)
  })

  it('stops reconnecting after max attempts', () => {
    const onMessage = vi.fn()
    const { result } = renderHook(() =>
      useWebSocket('ws://localhost/ws/s1', { onMessage, reconnectDelay: 100, maxReconnectAttempts: 1 })
    )
    act(() => MockWebSocket.instances[0].simulateClose())
    act(() => vi.advanceTimersByTime(200))
    // connect() was called but attemptsRef >= maxReconnectAttempts → no new instance
    expect(MockWebSocket.instances).toHaveLength(1)
    expect(result.current.exhausted).toBe(true)
  })

  it('exhausted stays false while attempts remain', () => {
    const onMessage = vi.fn()
    const { result } = renderHook(() =>
      useWebSocket('ws://localhost/ws/s1', { onMessage, reconnectDelay: 100, maxReconnectAttempts: 3 })
    )
    act(() => MockWebSocket.instances[0].simulateClose())
    act(() => vi.advanceTimersByTime(100))
    expect(MockWebSocket.instances).toHaveLength(2)
    expect(result.current.exhausted).toBe(false)
  })

  it('backs off exponentially between reconnect attempts', () => {
    const onMessage = vi.fn()
    renderHook(() =>
      useWebSocket('ws://localhost/ws/s1', { onMessage, reconnectDelay: 100, maxReconnectAttempts: 5 })
    )
    act(() => MockWebSocket.instances[0].simulateClose())
    expect(MockWebSocket.instances).toHaveLength(1)
    act(() => vi.advanceTimersByTime(99))
    expect(MockWebSocket.instances).toHaveLength(1)
    act(() => vi.advanceTimersByTime(1))
    expect(MockWebSocket.instances).toHaveLength(2) // first retry fires at 100ms

    act(() => MockWebSocket.instances[1].simulateClose())
    act(() => vi.advanceTimersByTime(199))
    expect(MockWebSocket.instances).toHaveLength(2)
    act(() => vi.advanceTimersByTime(1))
    expect(MockWebSocket.instances).toHaveLength(3) // second retry fires at 200ms (doubled)
  })

  it('caps backoff at maxReconnectDelay', () => {
    const onMessage = vi.fn()
    renderHook(() =>
      useWebSocket('ws://localhost/ws/s1', {
        onMessage,
        reconnectDelay: 1000,
        maxReconnectAttempts: 10,
        maxReconnectDelay: 1500,
      })
    )
    act(() => MockWebSocket.instances[0].simulateClose())
    act(() => vi.advanceTimersByTime(1000))
    expect(MockWebSocket.instances).toHaveLength(2) // first retry at base delay (1000ms)

    act(() => MockWebSocket.instances[1].simulateClose())
    // Uncapped exponential delay would be 2000ms; capped delay is 1500ms.
    act(() => vi.advanceTimersByTime(1499))
    expect(MockWebSocket.instances).toHaveLength(2)
    act(() => vi.advanceTimersByTime(1))
    expect(MockWebSocket.instances).toHaveLength(3)
  })

  it('does not reconnect if component unmounts before reconnect delay fires', () => {
    const onMessage = vi.fn()
    const { unmount } = renderHook(() =>
      useWebSocket('ws://localhost/ws/s1', { onMessage, reconnectDelay: 500 })
    )
    // Disconnect queues a reconnect timer
    act(() => MockWebSocket.instances[0].simulateOpen())
    act(() => MockWebSocket.instances[0].simulateClose())
    // Unmount before the timer fires: sets mountedRef.current = false
    unmount()
    // Timer fires: connect() sees !mountedRef.current and returns early
    act(() => vi.advanceTimersByTime(1000))
    expect(MockWebSocket.instances).toHaveLength(1)
  })

  it('does not send data when WebSocket is not open', () => {
    const onMessage = vi.fn()
    const { result } = renderHook(() => useWebSocket('ws://localhost/ws/s1', { onMessage }))
    MockWebSocket.instances[0].readyState = MockWebSocket.CLOSED
    act(() => result.current.send('hello'))
    expect(MockWebSocket.instances[0].sent).toHaveLength(0)
  })

  it('sends Enter and Ctrl-C behind a valid paste without closing the socket', () => {
    const { result } = renderHook(() => useWebSocket('ws://localhost/ws/s1', { onMessage: vi.fn() }))
    const ws = MockWebSocket.instances[0]
    act(() => ws.simulateOpen())
    act(() => result.current.send(new Uint8Array(1024 * 1024)))
    ws.bufferedAmount = 1024 * 1024
    act(() => { result.current.send(new Uint8Array([13])); result.current.send(new Uint8Array([3])) })
    expect(result.current.connected).toBe(true)
    expect(ws.sent.slice(1)).toEqual([new Uint8Array([13]), new Uint8Array([3])])
  })

  it('closes a congested socket without queueing or replaying input and retains recovery', () => {
    const { result } = renderHook(() => useWebSocket('ws://localhost/ws/s1', {
      onMessage: vi.fn(), reconnectDelay: 10, maxReconnectAttempts: 1,
    }))
    const ws = MockWebSocket.instances[0]
    act(() => ws.simulateOpen())
    ws.bufferedAmount = 2 * 1024 * 1024 + 1
    act(() => result.current.send(new Uint8Array([3])))
    expect(ws.sent).toEqual([])
    expect(result.current.connected).toBe(false)
    act(() => vi.advanceTimersByTime(10))
    expect(result.current.exhausted).toBe(true)
    act(() => result.current.reconnect())
    act(() => MockWebSocket.instances[1].simulateOpen())
    expect(MockWebSocket.instances[1].sent).toEqual([])
    expect(result.current.exhausted).toBe(false)
  })

  it('ignores callbacks from a replaced socket', () => {
    const onMessage = vi.fn()
    const { result } = renderHook(() => useWebSocket('ws://localhost/ws/s1', { onMessage }))
    const old = MockWebSocket.instances[0]
    act(() => result.current.reconnect())
    act(() => old.simulateOpen())
    act(() => old.simulateMessage(JSON.stringify({ type: 'replay', state: 'end' })))
    expect(result.current.connected).toBe(false)
    expect(onMessage).not.toHaveBeenCalled()
  })

  it('exhausts repeated short lived opens instead of resetting the retry budget forever', () => {
    const { result } = renderHook(() => useWebSocket('ws://localhost/ws/s1', {
      onMessage: vi.fn(), reconnectDelay: 10, maxReconnectAttempts: 3,
    }))
    for (let i = 0; i < 3; i++) {
      act(() => MockWebSocket.instances[i].simulateOpen())
      act(() => MockWebSocket.instances[i].simulateClose())
      act(() => vi.advanceTimersByTime(10 * 2 ** i))
    }
    expect(result.current.exhausted).toBe(true)
    expect(MockWebSocket.instances).toHaveLength(3)
  })

  it('restores the retry budget after a stable connection', () => {
    const { result } = renderHook(() => useWebSocket('ws://localhost/ws/s1', {
      onMessage: vi.fn(), reconnectDelay: 10, maxReconnectAttempts: 3,
    }))
    act(() => MockWebSocket.instances[0].simulateClose())
    act(() => vi.advanceTimersByTime(10))
    act(() => MockWebSocket.instances[1].simulateOpen())
    act(() => MockWebSocket.instances[1].simulateClose())
    act(() => vi.advanceTimersByTime(10))
    expect(MockWebSocket.instances).toHaveLength(2)
    act(() => vi.advanceTimersByTime(10))
    act(() => MockWebSocket.instances[2].simulateOpen())
    act(() => vi.advanceTimersByTime(30000))
    act(() => MockWebSocket.instances[2].simulateClose())
    act(() => vi.advanceTimersByTime(10))
    expect(MockWebSocket.instances).toHaveLength(4)
    expect(result.current.exhausted).toBe(false)
  })

  it('reconnect creates a new WebSocket connection', () => {
    const onMessage = vi.fn()
    const { result } = renderHook(() =>
      useWebSocket('ws://localhost/ws/s1', { onMessage })
    )
    act(() => MockWebSocket.instances[0].simulateOpen())

    const countBefore = MockWebSocket.instances.length
    act(() => result.current.reconnect())

    expect(MockWebSocket.instances.length).toBeGreaterThan(countBefore)
  })

  it('reconnect works even after max attempts are exhausted', () => {
    const onMessage = vi.fn()
    const { result } = renderHook(() =>
      useWebSocket('ws://localhost/ws/s1', { onMessage, reconnectDelay: 100, maxReconnectAttempts: 1 })
    )
    // Exhaust reconnect attempts
    act(() => MockWebSocket.instances[0].simulateClose())
    act(() => vi.advanceTimersByTime(200))
    expect(MockWebSocket.instances).toHaveLength(1) // stopped reconnecting
    expect(result.current.exhausted).toBe(true)

    act(() => result.current.reconnect())
    expect(MockWebSocket.instances).toHaveLength(2)
    expect(result.current.exhausted).toBe(false)
  })

  it('passes binary messages through without validation', () => {
    const onMessage = vi.fn()
    renderHook(() => useWebSocket('ws://localhost/ws/s1', { onMessage }))
    act(() => MockWebSocket.instances[0].simulateOpen())
    const buf = new ArrayBuffer(4)
    act(() => MockWebSocket.instances[0].simulateMessage(buf))
    expect(onMessage).toHaveBeenCalledWith(buf, true)
  })
})
