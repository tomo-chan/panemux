import { useEffect, useState } from 'react'
import { SessionResponseSchema } from '../schemas'
import { apiFetch } from '../utils/auth'

// useAgentBoardEnabled reports whether this instance runs the Agent Board
// (GET /api/session's agent_board_enabled), which is when the host menu
// offers to install and update agmsg.
export function useAgentBoardEnabled(): boolean {
  const [enabled, setEnabled] = useState(false)

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const res = await apiFetch('/api/session')
        if (!res.ok) return
        const data = SessionResponseSchema.parse(await res.json())
        if (!cancelled) setEnabled(data.agent_board_enabled)
      } catch {
        // Best-effort: the agmsg host tool simply stays hidden.
      }
    })()
    return () => {
      cancelled = true
    }
  }, [])

  return enabled
}
