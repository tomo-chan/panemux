import { onTopic } from '../utils/eventTopics'
import { acceptOverviewGitInfo, getGitInfoRevision, useGitInfoSelection } from './useGitInfo'
import { usePageVisibility } from './usePageVisibility'
import { useCallback, useEffect, useState } from 'react'
import { SessionInfo, SessionInfoListSchema } from '../schemas'
import { apiFetch } from '../utils/auth'

// A plain shell pane gets no event-stream touch when its branch changes, and a
// read made while `git checkout` was still running leaves the old branch in the
// server's 30 s cache. Reading again on this slow timer while a header is shown
// lets the server's stale-while-revalidate refresh run; its change touches
// `sessions`, which reads once more. Most of these reads are cache hits.
const GIT_INFO_FALLBACK_MS = 10000

export function useSessionsOverview(enabled = true): Record<string, SessionInfo> {
  const [sessionsById, setSessionsById] = useState<Record<string, SessionInfo>>({})
  const selection = useGitInfoSelection()
  const isVisible = usePageVisibility()

  const fetchSessions = useCallback(async (signal: AbortSignal) => {
    const revision = getGitInfoRevision()
    try {
      const query = new URLSearchParams(selection ? selection.split('\u0000').map((id) => ['git_info', id]) : [])
      const res = await apiFetch('/api/sessions' + (query.size ? '?' + query.toString() : ''), { signal })
      if (!res.ok) return
      const sessions = SessionInfoListSchema.parse(await res.json())
      if (signal.aborted) return
      for (const session of sessions) {
        if (session.git_info) acceptOverviewGitInfo(session.id, session.git_info, revision)
      }
      setSessionsById(Object.fromEntries(sessions.map((session) => [session.id, session])))
      return selection.split('\u0000').some((id) => id && !sessions.some((session) => session.id === id && session.git_info))
    } catch {
      // Session polling is best-effort for the dashboard.
    }
  }, [selection])


  useEffect(() => {
    if (!enabled || !isVisible) return

    const controller = new AbortController()
    let inFlight = false
    let again = false
    let retry: ReturnType<typeof setTimeout> | undefined
    // A touch during a read is kept for one more read after it: the read
    // may have missed the change.
    const poll = async (retryMissing = false) => {
      if (inFlight) { again = true; return }
      inFlight = true
      try {
        const missing = await fetchSessions(controller.signal)
        if (retryMissing && missing && !controller.signal.aborted) retry = setTimeout(() => { void poll() }, 500)
      } finally {
        inFlight = false
        if (again && !controller.signal.aborted) { again = false; void poll() }
      }
    }
    // Coalesce pane registrations from the same React commit into one request.
    void Promise.resolve().then(() => { if (!controller.signal.aborted) void poll(true) })
    // Read again whenever the event stream touches the panes' sessions.
    const leave = onTopic('sessions', () => { void poll() })
    const fallback = selection ? setInterval(() => { void poll() }, GIT_INFO_FALLBACK_MS) : undefined
    return () => { controller.abort(); leave(); clearTimeout(retry); clearInterval(fallback) }
  }, [enabled, fetchSessions, isVisible, selection])

  return sessionsById
}
