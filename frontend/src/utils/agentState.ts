import type { TaskState } from '../schemas'

// The one vocabulary for an agent's state. The task board, the Type in pane
// popup, pane and workspace attention and the Agent Board all show a state
// through this table, as a glyph, a label and a color together, so no state
// is told apart by color alone. Free-text self-reports are not states: they
// are shown as notes beside the observed state. See docs/ui/tasks.md.
export const AGENT_STATE: Record<TaskState, { label: string; glyph: string; color: string }> = {
  wait: { label: 'Waiting for input', glyph: '◆', color: '#e2b86b' },
  busy: { label: 'Working', glyph: '●', color: '#4ec9b0' },
  idle: { label: 'Idle', glyph: '○', color: '#7aa2f7' },
  run: { label: 'Running', glyph: '◎', color: '#8fa6c4' },
  unknown: { label: 'Unknown', glyph: '?', color: '#c586c0' },
  stop: { label: 'Stopped', glyph: '■', color: '#80858d' },
}

// The color of something with no observed state.
export const NO_STATE_COLOR = '#4b5565'

export function agentStateText(state: TaskState): string {
  return `${AGENT_STATE[state].glyph} ${AGENT_STATE[state].label}`
}
