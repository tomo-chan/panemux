import { acceptOverviewGitInfo, getGitInfoRevision, useGitInfoSelection } from './useGitInfo'
import { usePageVisibility } from './usePageVisibility'
import { useCallback, useEffect, useState } from 'react'
import { SessionInfo, SessionInfoListSchema } from '../schemas'

const SESSIONS_POLL_INTERVAL_MS = 10000

export function useSessionsOverview(enabled = true): Record<string, SessionInfo> {
  const [sessionsById, setSessionsById] = useState<Record<string, SessionInfo>>({})
  const selection = useGitInfoSelection()
  const isVisible = usePageVisibility()

  const fetchSessions = useCallback(async (signal: AbortSignal) => {
    const revision = getGitInfoRevision()
    try {
      const query = new URLSearchParams(selection ? selection.split('\u0000').map((id) => ['git_info', id]) : [])
      const res = await fetch('/api/sessions' + (query.size ? '?' + query.toString() : ''), { signal })
      if (!res.ok) return
      const sessions = SessionInfoListSchema.parse(await res.json())
      if (signal.aborted) return
      for (const session of sessions) {
        if (session.git_info) acceptOverviewGitInfo(session.id, session.git_info, revision)
      }
      setSessionsById(Object.fromEntries(sessions.map((session) => [session.id, session])))
    } catch {
      // Session polling is best-effort for the dashboard.
    }
  }, [selection])


  useEffect(() => {
    if (!enabled || !isVisible) return

    const controller = new AbortController()
    let inFlight = false
    const poll = async () => {
      if (inFlight) return
      inFlight = true
      try { await fetchSessions(controller.signal) } finally { inFlight = false }
    }
    // Coalesce pane registrations from the same React commit into one request.
    void Promise.resolve().then(() => { if (!controller.signal.aborted) void poll() })
    const interval = setInterval(() => { void poll() }, SESSIONS_POLL_INTERVAL_MS)
    return () => { controller.abort(); clearInterval(interval) }
  }, [enabled, fetchSessions, isVisible])

  return sessionsById
}
