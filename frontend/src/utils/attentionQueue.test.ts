import { describe, expect, it } from 'vitest'
import type { Task, TaskHost } from '../schemas'
import { attentionQueue } from './taskBoard'

function task(overrides: Partial<Task> = {}): Task {
  return {
    id: 'local:claude:7c21e0a4',
    host: '',
    agent: 'claude',
    session_id: '7c21e0a4-1111-2222-3333-444455556666',
    cwd: '/workspace/user/panemux',
    state: 'busy',
    location: { kind: 'tmux', tmux_session: 'task-7c21', attachable: true },
    ...overrides,
  }
}

describe('attentionQueue', () => {
  const host = (name: string, status: TaskHost['status']): TaskHost => ({ name, status })

  it('lists waiting tasks on answering hosts, the longest wait first', () => {
    const tasks = [
      task({ id: 'new', state: 'wait', status_since: '2026-12-10T10:05:00Z' }),
      task({ id: 'busy', state: 'busy', status_since: '2026-12-10T09:00:00Z' }),
      task({ id: 'old', state: 'wait', status_since: '2026-12-10T10:00:00Z' }),
      task({ id: 'nosince', state: 'wait' }),
      task({ id: 'remote', host: 'box', state: 'wait', status_since: '2026-12-10T08:00:00Z' }),
      task({ id: 'down', host: 'down', state: 'wait', status_since: '2026-12-10T07:00:00Z' }),
    ]
    const hosts = [host('', 'ok'), host('box', 'ok'), host('down', 'error')]

    expect(attentionQueue(tasks, hosts).map((t) => t.id)).toEqual(['remote', 'old', 'new', 'nosince'])
  })

  it('takes a host it has not heard of as answering', () => {
    expect(attentionQueue([task({ state: 'wait', host: 'later' })], []).length).toBe(1)
  })
})

describe('attentionQueue with unreadable times', () => {
  it('puts a wait whose time cannot be read last, consistently', () => {
    const tasks = [
      task({ id: 'bad', state: 'wait', status_since: 'not a time' }),
      task({ id: 'ok', state: 'wait', status_since: '2026-12-10T10:00:00Z' }),
    ]
    expect(attentionQueue(tasks, []).map((t) => t.id)).toEqual(['ok', 'bad'])
  })
})
