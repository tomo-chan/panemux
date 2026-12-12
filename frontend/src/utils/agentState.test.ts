import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { TaskStateSchema } from '../schemas'
import { AGENT_STATE, NO_STATE_COLOR, agentStateText } from './agentState'

describe('AGENT_STATE', () => {
  it('describes every task state with a distinct label, glyph and color', () => {
    const states = TaskStateSchema.options
    expect(Object.keys(AGENT_STATE).sort()).toEqual([...states].sort())
    for (const key of ['label', 'glyph', 'color'] as const) {
      const values = states.map((s) => AGENT_STATE[s][key])
      expect(new Set(values).size, key).toBe(states.length)
    }
    expect(states.map((s) => AGENT_STATE[s].color)).not.toContain(NO_STATE_COLOR)
  })

  it('writes a state as glyph and label so it never relies on color alone', () => {
    expect(agentStateText('wait')).toBe('◆ Waiting for input')
    expect(agentStateText('busy')).toBe('● Working')
    expect(agentStateText('idle')).toBe('○ Idle')
    expect(agentStateText('run')).toBe('◎ Running')
    expect(agentStateText('unknown')).toBe('? Unknown')
    expect(agentStateText('stop')).toBe('■ Stopped')
  })
})

describe('task board stylesheet', () => {
  it('declares each state color it uses as the table does', () => {
    const css = readFileSync(resolve(process.cwd(), 'src', 'styles', 'taskDashboard.css'), 'utf8')
    const declared = [...css.matchAll(/--td-st-(\w+): (#[0-9a-f]{6});/g)]
      .filter((m) => (TaskStateSchema.options as readonly string[]).includes(m[1]))
    expect(declared.map((m) => m[1]).sort()).toEqual(['busy', 'wait'])
    for (const [, state, color] of declared) {
      expect(color, state).toBe(AGENT_STATE[state as keyof typeof AGENT_STATE].color)
    }
  })
})
