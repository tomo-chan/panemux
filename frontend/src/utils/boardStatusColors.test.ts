import { describe, expect, it } from 'vitest'
import { AGENT_STATE, NO_STATE_COLOR } from './agentState'
import { boardStateText, colorForBoardState, formatRelativeTime, isStaleUpdatedAt } from './boardStatusColors'

describe('colorForBoardState', () => {
  it('colors an observed task state with the shared state color', () => {
    expect(colorForBoardState('busy', 'task')).toBe(AGENT_STATE.busy.color)
    expect(colorForBoardState('wait', 'task')).toBe(AGENT_STATE.wait.color)
  })

  it('never colors a self-report or an unknown value as a state', () => {
    expect(colorForBoardState('working', 'self_report')).toBe(NO_STATE_COLOR)
    expect(colorForBoardState('busy', 'self_report')).toBe(NO_STATE_COLOR)
    expect(colorForBoardState('working', 'task')).toBe(NO_STATE_COLOR)
    expect(colorForBoardState('busy')).toBe(NO_STATE_COLOR)
    expect(colorForBoardState(undefined, 'task')).toBe(NO_STATE_COLOR)
  })
})

describe('boardStateText', () => {
  it('writes an observed task state with its glyph and label', () => {
    expect(boardStateText('wait', 'task')).toBe('◆ Waiting for input')
  })

  it('leaves a self-report and an unknown task value as written', () => {
    expect(boardStateText('working', 'self_report')).toBe('working')
    expect(boardStateText('later', 'task')).toBe('later')
  })
})

describe('isStaleUpdatedAt', () => {
  const now = new Date('2026-08-14T12:10:00Z')

  it('is not stale just under the 5 minute threshold', () => {
    expect(isStaleUpdatedAt('2026-08-14T12:05:01Z', now)).toBe(false)
  })

  it('is stale just over the 5 minute threshold', () => {
    expect(isStaleUpdatedAt('2026-08-14T12:04:59Z', now)).toBe(true)
  })

  it('is not stale for an unparsable timestamp', () => {
    expect(isStaleUpdatedAt('not-a-date', now)).toBe(false)
  })
})

describe('formatRelativeTime', () => {
  const now = new Date('2026-08-14T12:10:00Z')

  it('formats seconds ago', () => {
    expect(formatRelativeTime('2026-08-14T12:09:48Z', now)).toBe('12s ago')
  })

  it('formats minutes ago', () => {
    expect(formatRelativeTime('2026-08-14T12:05:00Z', now)).toBe('5m ago')
  })

  it('formats hours ago', () => {
    expect(formatRelativeTime('2026-08-14T09:10:00Z', now)).toBe('3h ago')
  })

  it('formats days ago', () => {
    expect(formatRelativeTime('2026-08-10T12:10:00Z', now)).toBe('4d ago')
  })

  it('falls back to the raw string for an unparsable timestamp', () => {
    expect(formatRelativeTime('not-a-date', now)).toBe('not-a-date')
  })
})
