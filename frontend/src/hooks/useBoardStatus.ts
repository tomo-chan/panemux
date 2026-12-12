import { onTopic } from '../utils/eventTopics'
import { subscribePageVisibility } from './usePageVisibility'
import { useCallback, useSyncExternalStore } from 'react'
import { BoardIdentity, BoardParticipation, BoardMessage, BoardMessagesResponseSchema, BoardStatusEntry, BoardStatusResponseSchema } from '../schemas'

const MAX_MESSAGES = 500

interface UseBoardStatusOptions {
  enabled: boolean
  token: string
}

export interface UseBoardStatusResult {
  identities: Record<string, BoardIdentity>
  participation: Record<string, BoardParticipation>
  statuses: Record<string, BoardStatusEntry>
  messages: BoardMessage[]
  error: string | null
}

function errorMessageForStatus(status: number): string {
  if (status === 401 || status === 403) return 'Not authorized to view the agent board.'
  return `Failed to load board status (${status}).`
}

// useBoardStatus polls the Agent Board's status snapshot and incremental
// message history for the dashboard panel. See docs/backend/agent-board/relay.md
// and docs/api/agent-board.md: GET /api/board/status always returns a full
// snapshot, while GET /api/board/messages?since=<seq> is incremental against
// panemux's own monotonic cursor (not an agmsg-native id).
const EMPTY: UseBoardStatusResult = { identities: {}, participation: {}, statuses: {}, messages: [], error: null }
const stores = new Map<string, ReturnType<typeof createStore>>()

export function useBoardStatus({ enabled, token }: UseBoardStatusOptions): UseBoardStatusResult {
  const active = enabled && token !== ''
  const store = active ? (stores.get(token) ?? createStore(token)) : null
  const subscribe = useCallback((listener: () => void) => store ? store.subscribe(listener) : () => {}, [store])
  return useSyncExternalStore(subscribe, store ? store.getSnapshot : () => EMPTY)
}

function createStore(token: string) {
  let snapshot = EMPTY
  const listeners = new Set<() => void>()
  const update = (patch: Partial<UseBoardStatusResult>) => {
    snapshot = { ...snapshot, ...patch }
    for (const listener of listeners) listener()
  }
  const setIdentities = (identities: Record<string, BoardIdentity>) => update({ identities })
  const setParticipation = (participation: Record<string, BoardParticipation>) => update({ participation })
  const setStatuses = (statuses: Record<string, BoardStatusEntry>) => update({ statuses })
  const setError = (error: string | null) => update({ error })
  const setMessages = (messages: BoardMessage[] | ((prev: BoardMessage[]) => BoardMessage[])) =>
    update({ messages: typeof messages === 'function' ? messages(snapshot.messages) : messages })
  const lastSeqRef = { current: 0 }
  const epochRef = { current: '' }
  let inFlight = false
  let again = false
  let cancelled = { current: true }
  let leaveTopic: (() => void) | undefined
  let unsubscribeVisibility: (() => void) | undefined

  const poll = async (cancelledRef: { current: boolean }) => {
    const headers = { Authorization: `Bearer ${token}` }
    // The status and messages requests are independent, but both report
    // into one error slot — statusError takes priority over messagesError
    // so, e.g., an expired token surfaces even if the messages request
    // happened to still return something parseable. Neither branch calls
    // setError directly: doing so would let a later success on the other
    // request silently clobber an earlier failure's error (or vice versa).
    let statusError: string | null = null
    let messagesError: string | null = null

    try {
      const res = await fetch('/api/board/status', { headers })
      if (cancelledRef.current) return
      if (!res.ok) {
        statusError = errorMessageForStatus(res.status)
      } else {
        const data = BoardStatusResponseSchema.parse(await res.json())
        if (!cancelledRef.current) { setIdentities(data.identities); setStatuses(data.statuses); setParticipation(data.participation) }
      }
    } catch {
      statusError = 'Failed to load board status.'
    }
    if (cancelledRef.current) return

    const fetchMessagesPage = async (since: number) => {
      const res = await fetch(`/api/board/messages?since=${since}`, { headers })
      if (!res.ok) {
        messagesError = errorMessageForStatus(res.status)
        return null
      }
      return BoardMessagesResponseSchema.parse(await res.json())
    }

    // appendPage advances the cursor and appends only rows the feed does not
    // already hold. Filtering on the cursor's own previous value (rather than
    // tracking every seq ever seen) bounds this to O(1) state and is exact:
    // seq is server-assigned and monotonic, so anything at or below the
    // cursor is by definition a row already delivered.
    const appendPage = (page: { messages: BoardMessage[] }) => {
      const previousSeq = lastSeqRef.current
      for (const message of page.messages) {
        if (message.seq > lastSeqRef.current) lastSeqRef.current = message.seq
      }
      const fresh = page.messages.filter((message) => message.seq > previousSeq && !message.is_status)
      if (fresh.length > 0) {
        setMessages((prev) => [...prev, ...fresh].slice(-MAX_MESSAGES))
      }
    }

    try {
      let page = await fetchMessagesPage(lastSeqRef.current)
      if (cancelledRef.current) return
      if (page) {
        // A changed epoch means the server-side cache was rebuilt (panemux
        // restarted): the cursor we just sent counts against a numbering that
        // no longer exists, so every future poll would come back empty and
        // the feed would freeze without ever reporting an error. Drop what we
        // hold and re-read from the start of the new cache.
        if (epochRef.current !== page.epoch) {
          const staleCursor = lastSeqRef.current
          epochRef.current = page.epoch
          lastSeqRef.current = 0
          if (staleCursor > 0) {
            setMessages([])
            page = await fetchMessagesPage(0)
            if (cancelledRef.current) return
          }
        }
        if (page) appendPage(page)
      }
    } catch {
      messagesError = 'Failed to load board status.'
    }
    if (cancelledRef.current) return

    setError(statusError ?? messagesError)
  }

  const pollUnlessBusy = async () => {
    if (cancelled.current) return
    if (inFlight) { again = true; return }
    inFlight = true
    try {
      await poll(cancelled)
    } finally {
      inFlight = false
      if (again) {
        again = false
        void pollUnlessBusy()
      }
    }
  }
  const stop = () => {
    cancelled.current = true
    leaveTopic?.()
    leaveTopic = undefined
  }
  // Read when shown, then again whenever the event stream touches the board.
  const visibilityChanged = () => {
    if (document.visibilityState !== 'visible') { stop(); return }
    if (leaveTopic !== undefined) return
    cancelled = { current: false }
    void pollUnlessBusy()
    leaveTopic = onTopic('board', () => { void pollUnlessBusy() })
  }
  const store = {
    getSnapshot: () => snapshot,
    subscribe: (listener: () => void) => {
      listeners.add(listener)
      if (listeners.size === 1) {
        stores.set(token, store)
        unsubscribeVisibility = subscribePageVisibility(visibilityChanged)
        visibilityChanged()
      }
      return () => {
        listeners.delete(listener)
        if (listeners.size === 0) {
          stop()
          unsubscribeVisibility?.()
          stores.delete(token)
        }
      }
    },
  }
  stores.set(token, store)
  return store
}
