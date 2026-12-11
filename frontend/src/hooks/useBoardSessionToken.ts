import { useEffect, useState } from 'react'
import { SessionResponseSchema } from '../schemas'
import { apiFetch, authToken } from '../utils/auth'

export interface BoardSession {
  token: string
  commandCenterEnabled: boolean
  agentBoardEnabled: boolean
}

const DEFAULT_BOARD_SESSION: BoardSession = { token: '', commandCenterEnabled: false, agentBoardEnabled: false }

// useBoardSessionToken reports the stored token (see utils/auth) and which
// optional features this instance runs (GET /api/session), so the Agent
// Board and the command center know whether to show themselves.
export function useBoardSessionToken(): BoardSession {
  const [session, setSession] = useState<BoardSession>(DEFAULT_BOARD_SESSION)

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const res = await apiFetch('/api/session')
        if (!res.ok) return
        const data = SessionResponseSchema.parse(await res.json())
        if (!cancelled) {
          setSession({
            token: authToken(),
            commandCenterEnabled: data.command_center_enabled,
            agentBoardEnabled: data.agent_board_enabled,
          })
        }
      } catch {
        // Best-effort: the board and command center simply stay unavailable.
      }
    })()
    return () => {
      cancelled = true
    }
  }, [])

  return session
}
