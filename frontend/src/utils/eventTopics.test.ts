import { describe, expect, it, vi } from 'vitest'
import type { EventTopic, TaskEventFrame } from '../schemas'
import { onTopic, touchTopicsFor } from './eventTopics'

const at = { epoch: 'e', seq: 1 }
const task = { id: 't', host: '', agent: 'claude', state: 'busy' as const, location: { kind: 'outside' as const, attachable: false } }

describe('event topics', () => {
  it('tells each listener of its topic, until it leaves', () => {
    const tasks = vi.fn()
    const board = vi.fn()
    const leave = onTopic('tasks', tasks)
    onTopic('board', board)()

    touchTopicsFor({ type: 'touch', ...at, topic: 'tasks' })
    touchTopicsFor({ type: 'touch', ...at, topic: 'board' })
    expect(tasks).toHaveBeenCalledTimes(1)
    expect(board).not.toHaveBeenCalled()

    leave()
    touchTopicsFor({ type: 'touch', ...at, topic: 'tasks' })
    expect(tasks).toHaveBeenCalledTimes(1)
  })

  it.each<[string, TaskEventFrame, EventTopic[]]>([
    ['snapshot', { type: 'snapshot', ...at, hosts: [], tasks: [] }, ['tasks', 'board', 'sessions']],
    ['task added', { type: 'task', ...at, op: 'added', task }, ['tasks', 'board', 'sessions']],
    ['task removed', { type: 'task', ...at, op: 'removed', task }, ['tasks', 'board', 'sessions']],
    ['task state changed', { type: 'task', ...at, op: 'changed', prev_state: 'wait', task }, ['tasks', 'board', 'sessions']],
    ['task changed in its state', { type: 'task', ...at, op: 'changed', prev_state: 'busy', task }, ['board', 'sessions']],
    ['host', { type: 'host', ...at, op: 'changed', host: { name: '', status: 'ok' } }, ['tasks']],
    ['touch', { type: 'touch', ...at, topic: 'sessions' }, ['sessions']],
  ])('a %s frame touches what it can change', (_name, frame, topics) => {
    const seen: string[] = []
    const leaves = (['tasks', 'board', 'sessions'] as const).map((t) => onTopic(t, () => seen.push(t)))
    touchTopicsFor(frame)
    leaves.forEach((leave) => leave())
    expect(seen).toEqual(topics)
  })
})
