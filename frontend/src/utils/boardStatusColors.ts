// boardStatusColors colors an Agent Board identity and formats the status
// snapshot's updated_at timestamp for BoardDashboardPanel.

import { TaskStateSchema, type BoardIdentity } from '../schemas'
import { AGENT_STATE, NO_STATE_COLOR, agentStateText } from './agentState'

// Only an observed task state is a state (utils/agentState). A self-report is
// free text shown as a note beside it, never colored as a state.
export function colorForBoardState(state: string | undefined, source?: BoardIdentity['source']): string {
  const parsed = TaskStateSchema.safeParse(state)
  return source === 'task' && parsed.success ? AGENT_STATE[parsed.data].color : NO_STATE_COLOR
}

// boardStateText writes an identity's state: an observed task state through
// the shared vocabulary, anything else as the text it is.
export function boardStateText(state: string, source: BoardIdentity['source']): string {
  const parsed = TaskStateSchema.safeParse(state)
  return source === 'task' && parsed.success ? agentStateText(parsed.data) : state
}

const STALE_THRESHOLD_MS = 5 * 60 * 1000

// isStaleUpdatedAt reports whether a status entry's updated_at timestamp is
// older than the 5 minute staleness threshold. An unparsable timestamp is
// treated as not stale, rather than as always-stale or throwing — the
// dashboard should not visually penalize a row just because its timestamp
// couldn't be parsed.
export function isStaleUpdatedAt(updatedAt: string, now: Date = new Date()): boolean {
  const parsed = new Date(updatedAt).getTime()
  if (Number.isNaN(parsed)) return false
  return now.getTime() - parsed > STALE_THRESHOLD_MS
}

// formatRelativeTime renders an RFC3339 timestamp as a short "Ns/Nm/Nh/Nd
// ago" string. Falls back to the raw input string when it can't be parsed,
// matching CommandHistoryPanel's own formatTimestamp fallback convention.
export function formatRelativeTime(value: string, now: Date = new Date()): string {
  const parsed = new Date(value).getTime()
  if (Number.isNaN(parsed)) return value

  const diffMs = Math.max(0, now.getTime() - parsed)
  const diffSec = Math.floor(diffMs / 1000)
  if (diffSec < 60) return `${diffSec}s ago`

  const diffMin = Math.floor(diffSec / 60)
  if (diffMin < 60) return `${diffMin}m ago`

  const diffHour = Math.floor(diffMin / 60)
  if (diffHour < 24) return `${diffHour}h ago`

  const diffDay = Math.floor(diffHour / 24)
  return `${diffDay}d ago`
}
