import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { Task, TaskHost } from '../schemas'
import { AttentionQueue } from './AttentionQueue'

function task(overrides: Partial<Task>): Task {
  return {
    id: 'local:claude:a',
    host: '',
    agent: 'claude',
    session_id: 'a',
    cwd: '/workspace/user/alpha',
    state: 'wait',
    location: { kind: 'tmux', tmux_session: 'task-a', attachable: true },
    ...overrides,
  }
}

const hosts: TaskHost[] = [{ name: '', status: 'ok' }, { name: 'down', status: 'error' }]
const now = Date.parse('2026-12-10T10:10:00Z')

function renderQueue(tasks: Task[], props: Partial<React.ComponentProps<typeof AttentionQueue>> = {}) {
  const handlers = { onOpen: vi.fn(), onTypeIn: vi.fn(), onInputGiven: vi.fn(async () => null as string | null) }
  render(<AttentionQueue tasks={tasks} hosts={hosts} panes={new Map()} nowMs={now} {...handlers} {...props} />)
  return handlers
}

describe('AttentionQueue', () => {
  it('says nothing is waiting and lists nothing', () => {
    renderQueue([task({ state: 'busy' })])
    expect(screen.getByRole('heading', { name: /Attention/ })).toHaveTextContent('nothing waiting')
    expect(screen.queryByRole('list')).toBeNull()
  })

  it('lists waits on answering hosts, longest first, and opens one', () => {
    const handlers = renderQueue([
      task({ id: 'b', cwd: '/w/beta', status_since: '2026-12-10T10:08:00Z', waiting_for: 'approve Bash' }),
      task({ id: 'a', cwd: '/w/alpha', status_since: '2026-12-10T10:00:00Z' }),
      task({ id: 'x', cwd: '/w/gone', host: 'down' }),
    ])
    expect(screen.getByRole('heading', { name: /Attention/ })).toHaveTextContent('2 waiting')
    const rows = screen.getAllByRole('listitem')
    expect(rows.map((row) => within(row).getByText(/^(alpha|beta)$/).textContent)).toEqual(['alpha', 'beta'])
    expect(within(rows[0]).getByText('◆ Waiting for input')).toBeInTheDocument()
    expect(within(rows[1]).getByText('approve Bash')).toBeInTheDocument()

    fireEvent.click(within(rows[0]).getAllByRole('button')[0])
    expect(handlers.onOpen).toHaveBeenCalledWith(expect.objectContaining({ id: 'a' }))
  })

  it('says why a wait cannot be opened from here', () => {
    renderQueue([task({ location: { kind: 'outside', attachable: false } })])
    const open = screen.getAllByRole('button')[0]
    expect(open).toBeDisabled()
    expect(open).toHaveTextContent('Cannot open from here: running outside tmux, not in a panemux pane')
  })

  it('types into a tmux task and marks a codex permission wait answered, showing a failure', async () => {
    const onInputGiven = vi.fn(async () => 'host refused')
    const handlers = renderQueue(
      [task({ agent: 'codex', wait_signature: 'w1-x', waiting_for: 'a permission request from codex' })],
      { onInputGiven },
    )
    fireEvent.click(screen.getByRole('button', { name: 'Type in pane' }))
    expect(handlers.onTypeIn).toHaveBeenCalledWith(expect.objectContaining({ id: 'local:claude:a' }), expect.any(HTMLElement))
    fireEvent.click(screen.getByRole('button', { name: 'Input given' }))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('host refused'))
  })

  it('moves between rows with j and k only while the list has focus', () => {
    renderQueue([task({ id: 'a', cwd: '/w/alpha' }), task({ id: 'b', cwd: '/w/beta' })])
    const [first, second] = screen.getAllByRole('listitem').map((row) => within(row).getAllByRole('button')[0])
    first.focus()
    fireEvent.keyDown(first, { key: 'j' })
    expect(second).toHaveFocus()
    fireEvent.keyDown(second, { key: 'j' })
    expect(second).toHaveFocus()
    fireEvent.keyDown(second, { key: 'k' })
    expect(first).toHaveFocus()
    fireEvent.keyDown(first, { key: 'j', metaKey: true })
    expect(first).toHaveFocus()
    fireEvent.keyDown(first, { key: 'x' })
    expect(first).toHaveFocus()
  })
})
