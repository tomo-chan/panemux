import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { Task, TaskHost } from '../schemas'
import { AttentionQueue } from './AttentionQueue'
import { attentionQueue } from '../utils/taskBoard'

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
  const handlers = { onOpen: vi.fn(), onInputGiven: vi.fn(async () => null as string | null) }
  const view = (t: Task[], p: Partial<React.ComponentProps<typeof AttentionQueue>> = props) => (
    <AttentionQueue
      queue={attentionQueue(t, p.hosts ?? hosts)} hosts={hosts} loaded panes={new Map()} nowMs={now}
      typeInButton={(row) => <button type="button" aria-label={`Type in pane: ${row.id}`}>Type in pane</button>}
      {...handlers} {...p}
    />
  )
  const result = render(view(tasks))
  return { ...handlers, rerender: (t: Task[], p?: Partial<React.ComponentProps<typeof AttentionQueue>>) => result.rerender(view(t, p)) }
}

const heading = () => screen.getByRole('heading', { name: /Attention/ })

describe('AttentionQueue', () => {
  it('says nothing is waiting only once it knows, and names hosts that do not answer', () => {
    const { rerender } = renderQueue([task({ state: 'busy' })], { loaded: false })
    expect(heading()).toHaveTextContent('loading…')
    rerender([task({ state: 'busy' })], { loaded: true, hosts: [{ name: '', status: 'ok' }] })
    expect(heading()).toHaveTextContent('nothing waiting')
    expect(heading()).not.toHaveTextContent('not answering')
    rerender([task({ state: 'busy' })], { loaded: true })
    expect(heading()).toHaveTextContent('nothing waiting · 1 host not answering')
    expect(screen.queryByRole('list')).toBeNull()
  })

  it('names the region by its title alone, whatever the count says', () => {
    renderQueue([task({})])
    expect(screen.getByRole('region', { name: 'Attention' })).toBeInTheDocument()
  })

  it('says a count may be out of date once a read failed and the stream is down', () => {
    const { rerender } = renderQueue([task({})], { stale: true })
    expect(heading()).toHaveTextContent('1 waiting (as of last read)')
    rerender([], { stale: true })
    expect(heading()).toHaveTextContent('nothing waiting (as of last read)')
    rerender([], { stale: false })
    expect(heading()).not.toHaveTextContent('as of last read')
  })

  it('tells a host still connecting from one that does not answer, and leaves out the waits of both', () => {
    const mixed: TaskHost[] = [{ name: '', status: 'ok' }, { name: 'down', status: 'error' }, { name: 'new', status: 'connecting' }]
    renderQueue([task({ host: 'new' }), task({ id: 'x', host: 'down' })], { hosts: mixed })
    expect(heading()).toHaveTextContent('nothing waiting · 1 host not answering · 1 host connecting')
  })

  it('keeps a row, and the focus in it, when its task waits again with a new wait', () => {
    const wait = task({ agent: 'codex', wait_signature: 'w1-x', waiting_for: 'a permission request from codex' })
    const { rerender } = renderQueue([wait])
    const open = screen.getAllByRole('button')[0]
    open.focus()
    rerender([{ ...wait, wait_signature: 'w1-y' }])
    expect(screen.getAllByRole('button')[0]).toBe(open)
    expect(open).toHaveFocus()
  })

  it('shows no age, and no dangling separator, for a wait of unreadable time', () => {
    renderQueue([task({ status_since: 'not a time' })])
    expect(screen.getByText(/^Local · claude$/)).toBeInTheDocument()
  })

  it('says the queue is unknown when the first list could not be read', () => {
    renderQueue([], { loaded: false, failed: true })
    expect(heading()).toHaveTextContent('unknown: tasks could not be read')
    expect(heading()).not.toHaveTextContent('loading…')
  })

  it('lists waits on answering hosts, longest first, and opens one', () => {
    const handlers = renderQueue([
      task({ id: 'b', cwd: '/w/beta', status_since: '2026-12-10T10:08:00Z', waiting_for: 'approve Bash' }),
      task({ id: 'a', cwd: '/w/alpha', status_since: '2026-12-10T10:00:00Z' }),
      task({ id: 'x', cwd: '/w/gone', host: 'down' }),
    ])
    expect(heading()).toHaveTextContent('2 waiting')
    const rows = screen.getAllByRole('listitem')
    expect(rows.map((row) => within(row).getByText(/^(alpha|beta)$/).textContent)).toEqual(['alpha', 'beta'])
    expect(within(rows[0]).getByText('◆ Waiting for input')).toBeInTheDocument()
    expect(within(rows[1]).getByText('approve Bash')).toBeInTheDocument()

    fireEvent.click(within(rows[0]).getAllByRole('button')[0])
    expect(handlers.onOpen).toHaveBeenCalledWith(expect.objectContaining({ id: 'a' }))
  })

  it('keeps a row it cannot open focusable, says why, and does not open it', () => {
    const handlers = renderQueue([task({ location: { kind: 'outside', attachable: false } })])
    const open = screen.getAllByRole('button')[0]
    expect(open).toHaveAttribute('aria-disabled', 'true')
    expect(open).toHaveTextContent('Cannot open from here: running outside tmux, not in a panemux pane')
    fireEvent.click(open)
    expect(handlers.onOpen).not.toHaveBeenCalled()
  })

  it('marks a codex permission wait answered once at a time, and shows a failure only for that wait', async () => {
    let answer: ((failure: string | null) => void) | undefined
    const onInputGiven = vi.fn(() => new Promise<string | null>((resolve) => { answer = resolve }))
    const wait = task({ agent: 'codex', wait_signature: 'w1-x', waiting_for: 'a permission request from codex' })
    const { rerender } = renderQueue([wait], { onInputGiven })
    const give = screen.getByRole('button', { name: 'Input given: alpha' })
    fireEvent.click(give)
    expect(give).toBeDisabled()
    fireEvent.click(give)
    expect(onInputGiven).toHaveBeenCalledTimes(1)
    answer?.('host refused')
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('host refused'))
    expect(give).toBeEnabled()

    rerender([{ ...wait, wait_signature: 'w1-y' }], { onInputGiven })
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('moves between rows with j and k from any control of a row, past rows it cannot open', () => {
    renderQueue([
      task({ id: 'a', cwd: '/w/alpha', agent: 'codex', wait_signature: 'w1-a', waiting_for: 'a permission request from codex' }),
      task({ id: 'b', cwd: '/w/beta', location: { kind: 'outside', attachable: false } }),
      task({ id: 'c', cwd: '/w/gamma' }),
    ])
    const rows = screen.getAllByRole('listitem')
    const opens = rows.map((row) => within(row).getAllByRole('button')[0])
    const give = within(rows[0]).getByRole('button', { name: 'Input given: alpha' })
    give.focus()
    fireEvent.keyDown(give, { key: 'j' })
    expect(opens[1]).toHaveFocus()
    fireEvent.keyDown(opens[1], { key: 'j' })
    expect(opens[2]).toHaveFocus()
    fireEvent.keyDown(opens[2], { key: 'j' })
    expect(opens[2]).toHaveFocus()
    fireEvent.keyDown(opens[2], { key: 'k' })
    expect(opens[1]).toHaveFocus()
    fireEvent.keyDown(opens[1], { key: 'j', metaKey: true })
    expect(opens[1]).toHaveFocus()
    fireEvent.keyDown(opens[1], { key: 'x' })
    expect(opens[1]).toHaveFocus()
  })
})
