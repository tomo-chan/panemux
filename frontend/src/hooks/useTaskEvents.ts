import { wsProtocols } from '../utils/auth'
import { useEffect, useRef, useState } from 'react'
import type { TaskEventFrame } from '../schemas'
import { applyTaskEventFrame, type TaskEventStore } from '../utils/taskEvents'
import { endStream, setStreamLive, touchTopicsFor } from '../utils/eventTopics'

/** connecting until the first snapshot; offline from a lost stream until the next one. */
export type TaskEventConnectionStatus = 'connecting' | 'live' | 'offline'

/** One applied frame, with what the tab held before it and after it. */
export interface TaskEventChange {
  before: TaskEventStore | null
  frame: TaskEventFrame
  after: TaskEventStore
}

export interface TaskEventsState {
  /** Null until the connection's snapshot, and after the stream is lost. */
  store: TaskEventStore | null
  status: TaskEventConnectionStatus
}

const FIRST_RETRY_MS = 2_000
const LAST_RETRY_MS = 30_000

/**
 * The tab's one connection to /ws/tasks/events (issue #279,
 * docs/backend/tasks/events.md#store-and-connection). Every frame goes through
 * applyTaskEventFrame; one it refuses discards what the tab holds and the
 * stream is opened again for a fresh snapshot. A lost connection is retried
 * from 2 to 30 seconds apart with no limit, and the stream stays open while
 * the page is hidden, since that is when notifications matter.
 *
 * onChange is read when a frame arrives, so a new callback on every render
 * does not reopen the stream.
 */
export function useTaskEvents(onChange: (change: TaskEventChange) => void): TaskEventsState {
  const [state, setState] = useState<TaskEventsState>({ store: null, status: 'connecting' })
  const onChangeRef = useRef(onChange)

  useEffect(() => {
    onChangeRef.current = onChange
  }, [onChange])

  // The screens read on a slow timer only while the stream is down. The timer
  // is kept across connecting and offline, which alternate faster than it runs.
  useEffect(() => {
    setStreamLive(state.status === 'live')
  }, [state.status])
  useEffect(() => endStream, [])

  useEffect(() => {
    let socket: WebSocket | null = null
    let retryTimer: number | null = null
    let retryMs = FIRST_RETRY_MS
    let store: TaskEventStore | null = null
    let stopped = false

    const scheduleRetry = () => {
      if (stopped || retryTimer !== null) return
      retryTimer = window.setTimeout(() => {
        retryTimer = null
        connect()
      }, retryMs)
      retryMs = Math.min(retryMs * 2, LAST_RETRY_MS)
    }

    const lose = (lost: WebSocket) => {
      if (lost !== socket) return
      socket = null
      lost.onmessage = null
      lost.onclose = null
      lost.onerror = null
      lost.close()
      store = null
      setState({ store: null, status: 'offline' })
      scheduleRetry()
    }

    const connect = () => {
      const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
      const opened = new WebSocket(`${protocol}//${location.host}/ws/tasks/events`, wsProtocols())
      socket = opened

      opened.onmessage = (event) => {
        let raw: unknown
        try {
          raw = typeof event.data === 'string' ? JSON.parse(event.data) : null
        } catch {
          raw = null
        }
        const before = store
        const result = applyTaskEventFrame(before, raw)
        if (!result.ok) {
          lose(opened)
          return
        }
        store = result.store
        setState({ store: result.store, status: 'live' })
        if (!result.frame) return
        if (result.frame.type === 'snapshot') retryMs = FIRST_RETRY_MS
        onChangeRef.current({ before, frame: result.frame, after: result.store })
        touchTopicsFor(result.frame)
      }
      opened.onclose = () => lose(opened)
      opened.onerror = () => lose(opened)
    }

    connect()

    return () => {
      stopped = true
      if (retryTimer !== null) window.clearTimeout(retryTimer)
      const open = socket
      socket = null
      if (open) {
        open.onmessage = null
        open.onclose = null
        open.onerror = null
        open.close()
      }
    }
  }, [])

  return state
}
