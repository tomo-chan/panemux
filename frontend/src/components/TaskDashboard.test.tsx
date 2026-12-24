import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { useState } from 'react'
import { TaskDashboard as ControlledTaskDashboard, INITIAL_TASK_DASHBOARD_VIEW_STATE, type TaskDashboardProps } from './TaskDashboard'
import type { TasksState } from '../hooks/useTasks'
import type { SSHConnectionsState } from '../hooks/useSSHConnections'
import type { AgentInfo, Task, TasksResponse, Workspace } from '../schemas'

// Keep view settings in a parent, as App does, including across rerenders.
function TaskDashboard(props: Omit<TaskDashboardProps, 'viewState' | 'onViewStateChange'>) {
  const [viewState, setViewState] = useState(INITIAL_TASK_DASHBOARD_VIEW_STATE)
  return <ControlledTaskDashboard {...props} viewState={viewState} onViewStateChange={setViewState} />
}

const NOW = Date.parse('2026-09-25T12:00:00Z')

function task(overrides: Partial<Task>): Task {
  return {
    id: 'local:claude:a',
    host: '',
    agent: 'claude',
    session_id: 'aaaaaaaa-0000',
    cwd: '/workspace/user/panemux',
    state: 'busy',
    status_since: '2026-09-25T11:57:00Z',
    location: { kind: 'tmux', tmux_session: 'task-a', attachable: true },
    actions: { summary: { status: 'available' } },
    ...overrides,
  }
}

const agents: AgentInfo[] = [
  { id: 'claude', display_name: 'Claude Code', capabilities: ['detect', 'collect', 'launch', 'resume', 'summary'], notes: {} },
  { id: 'codex', display_name: 'Codex', capabilities: ['detect', 'collect', 'launch', 'resume', 'summary'], notes: {} },
  { id: 'cursor', display_name: 'Cursor', capabilities: ['detect', 'board'], notes: {} },
]

const sessionInfoMissing = (detail: string) => ({ status: 'unavailable' as const, reason: 'session_info_missing', detail })

const response: TasksResponse = {
  agents,
  hosts: [
    { name: '', status: 'ok', collected_at: '2026-09-25T12:00:00Z' },
    { name: 'dev-server', status: 'ok', collected_at: '2026-09-25T12:00:00Z' },
    { name: 'gpu-box', status: 'error', error: 'connect to gpu-box: i/o timeout' },
    { name: 'slow-box', status: 'connecting' },
  ],
  tasks: [
    task({ id: 'wait-1', state: 'wait', waiting_for: 'input needed', cwd: '/workspace/user/panemux' }),
    task({
      id: 'busy-1', state: 'busy', host: 'dev-server', cwd: '/remote/home/demo/payment',
      location: { kind: 'tmux', tmux_session: 'infra', attachable: true },
      git: {
        repo: 'payment', branch: 'PAY-418-retry', pr_number: 87, pr_url: 'https://github.com/example-org/payment/pull/87',
        issues: [
          { number: 252, url: 'https://github.com/example-org/payment/issues/252', repo: 'example-org/payment' },
          { number: 9, url: 'https://github.com/example-org/infra/issues/9', repo: 'example-org/infra' },
        ],
        autolinks: [
          { text: 'PAY-418', url: 'https://jira.example.com/browse/PAY-418' },
          { text: 'OPS-77', url: 'https://jira.example.com/browse/OPS-77' },
        ],
      },
    }),
    task({ id: 'idle-1', state: 'idle', cwd: '/workspace/user/docs', location: { kind: 'outside', attachable: false } }),
    task({
      id: 'run-1', state: 'run', agent: 'codex', session_id: undefined, cwd: '/workspace/user/api',
      actions: { summary: sessionInfoMissing('the task has no session ID yet') },
    }),
    task({
      id: 'stop-1', state: 'stop', cwd: '/workspace/user/old', location: { kind: 'none', attachable: false },
      actions: { resume: sessionInfoMissing('the session ID is not one claude resumes'), summary: { status: 'available' } },
    }),
  ],
}

const workspaces: Workspace[] = [
  {
    id: 'remote',
    title: 'Remote',
    layout: {
      direction: 'horizontal',
      children: [{ size: 100, pane: { id: 'p-infra', type: 'ssh_tmux', connection: 'dev-server', tmux_session: 'infra', title: 'infra' } }],
    },
  },
]

function tasksState(overrides: Partial<TasksState> = {}): TasksState {
  return {
    data: response,
    error: null,
    loading: false,
    updatedAt: NOW - 8000,
    refresh: vi.fn().mockResolvedValue(undefined),
    reconnect: vi.fn().mockResolvedValue(undefined),
    saveRecord: vi.fn().mockResolvedValue(null),
    launch: vi.fn().mockResolvedValue({ ok: false, error: 'not stubbed' }),
    resume: vi.fn().mockResolvedValue({ ok: false, error: 'not stubbed' }),
    requestSummary: vi.fn().mockResolvedValue(null),
    inputGiven: vi.fn().mockResolvedValue(null),
    attach: vi.fn().mockResolvedValue({ ok: false, error: 'not stubbed' }),
    detach: vi.fn().mockResolvedValue(undefined),
    hostSessionName: vi.fn().mockResolvedValue({ ok: false, error: 'not stubbed' }),
    hostTerminal: vi.fn().mockResolvedValue({ ok: false, error: 'not stubbed' }),
    closeHostTerminal: vi.fn().mockResolvedValue(undefined),
    codexHook: vi.fn().mockResolvedValue({ ok: true, launched: { status: 'absent' } }),
    setCodexHookAuto: vi.fn().mockResolvedValue({ ok: false, error: 'not stubbed' }),
    installCodexHook: vi.fn().mockResolvedValue({ ok: false, error: 'not stubbed' }),
    ...overrides,
  }
}

const table = () => screen.getByRole('table', { name: 'Tasks' })
const rows = () => within(table()).getAllByTestId(/^task-row-/).map(row => row.getAttribute('data-task-id'))

function renderDashboard(state: TasksState = tasksState(), onOpenTask = vi.fn(), onShowWorkspaces = vi.fn()) {
  render(
    <TaskDashboard
      tasksState={state}
      workspaces={workspaces}
      onOpenTask={onOpenTask}
      onShowWorkspaces={onShowWorkspaces}
      now={() => NOW}
    />,
  )
  return { onOpenTask, onShowWorkspaces }
}

function hostsState(overrides: Partial<SSHConnectionsState> = {}): SSHConnectionsState {
  return {
    connections: [],
    sshConfigNames: ['gpu-box'],
    loading: false,
    error: null,
    load: vi.fn().mockResolvedValue(undefined),
    create: vi.fn().mockResolvedValue(null),
    update: vi.fn().mockResolvedValue(null),
    remove: vi.fn().mockResolvedValue(null),
    ...overrides,
  }
}

describe('TaskDashboard', () => {
  it.each([120, 180])('compensates notification overlap and leaves uncovered cards in place (%s px band)', bandBottom => {
    let cardTop = 90
    const geometry = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      const top = this.dataset.taskId === 'busy-1' ? cardTop : 0
      const bottom = this.classList.contains('td-group-band') ? bandBottom : top
      return { top, bottom, left: 0, right: 0, x: 0, y: top, width: 0, height: bottom - top, toJSON: () => ({}) }
    })
    try {
      const props = { tasksState: tasksState(), workspaces, onOpenTask: vi.fn(), onShowWorkspaces: vi.fn() }
      const view = render(<TaskDashboard {...props} />)
      fireEvent.change(screen.getByLabelText('Group tasks by'), { target: { value: 'host' } })
      const board = screen.getByRole('region', { name: 'Task board' })
      board.scrollTop = 200
      view.rerender(<TaskDashboard {...props} focusRequest={{ taskId: 'busy-1', seq: 1 }} />)
      const uncoveredScrollTop = 200 - (bandBottom - cardTop)
      expect(board.scrollTop).toBe(uncoveredScrollTop)
      for (const [index, top] of [bandBottom, bandBottom + 30].entries()) {
        cardTop = top
        view.rerender(<TaskDashboard {...props} focusRequest={{ taskId: 'busy-1', seq: index + 2 }} />)
        expect(board.scrollTop).toBe(uncoveredScrollTop)
      }
      expect(within(screen.getByTestId('task-card-busy-1')).getByRole('button', { name: 'payment' })).toHaveFocus()
    } finally {
      geometry.mockRestore()
    }
  })

  // A board wider than the space beside the detail panel scrolls sideways;
  // with no task card in it nothing else takes focus, so the board itself does.
  it('lets the keyboard reach and scroll the board, empty or not', () => {
    renderDashboard(tasksState({ data: { hosts: [{ name: '', status: 'ok' }], tasks: [] } }))
    const board = screen.getByRole('region', { name: 'Task board' })
    expect(board).toHaveAttribute('tabindex', '0')
    board.focus()
    expect(board).toHaveFocus()
  })

  it('places each task in its state column with a count', () => {
    renderDashboard()
    const column = (name: string) => screen.getByRole('region', { name })
    expect(within(column('Waiting for input')).getByTestId('task-card-wait-1')).toBeInTheDocument()
    expect(within(column('Working')).getByTestId('task-card-busy-1')).toBeInTheDocument()
    expect(within(column('Idle')).getByTestId('task-card-idle-1')).toBeInTheDocument()
    expect(within(column('Running / unknown')).getByTestId('task-card-run-1')).toBeInTheDocument()
    expect(within(column('Stopped')).getByTestId('task-card-stop-1')).toBeInTheDocument()
    expect(within(column('Working')).getByRole('heading', { level: 2 })).toHaveTextContent('Working1')
  })

  it('shows why a task waits and how long it has', () => {
    renderDashboard()
    const card = screen.getByTestId('task-card-wait-1')
    expect(card).toHaveTextContent('input needed · open the pane to respond')
    expect(within(card).getByTitle('Waiting for input for 3m')).toHaveTextContent('3m')
  })

  it('shows every host, a reconnect for a failed one, and running counts', () => {
    const state = tasksState()
    renderDashboard(state)
    const hosts = screen.getByRole('list', { name: 'Hosts' })
    expect(hosts).toHaveTextContent('Local 3 running')
    expect(hosts).toHaveTextContent('dev-server 1 running')
    expect(hosts).toHaveTextContent('slow-box connecting…')
    expect(hosts).toHaveTextContent('gpu-box connect to gpu-box: i/o timeout')

    fireEvent.click(within(hosts).getByRole('button', { name: 'Reconnect' }))
    expect(state.reconnect).toHaveBeenCalledWith('gpu-box')
  })

  it('offers no reconnect for the panemux host itself', () => {
    renderDashboard(tasksState({ data: { hosts: [{ name: '', status: 'error', error: 'sh: not found' }], tasks: [] } }))
    expect(screen.queryByRole('button', { name: 'Reconnect' })).not.toBeInTheDocument()
  })

  it('makes only a reachable remote host a button that opens its connection menu (issue #314)', () => {
    renderDashboard()
    const hosts = screen.getByRole('list', { name: 'Hosts' })
    const chips = within(hosts).getAllByRole('button', { name: /^Open a terminal on / })
    expect(chips.map((chip) => chip.getAttribute('aria-label'))).toEqual(['Open a terminal on dev-server'])
    expect(chips[0]).toHaveAttribute('aria-haspopup', 'dialog')
    expect(chips[0]).toHaveAttribute('aria-expanded', 'false')
    expect(chips[0]).toHaveTextContent('dev-server 1 running')
  })

  it('opens and closes the connection menu from the chip, returning focus to it (issue #314)', () => {
    renderDashboard()
    const chip = screen.getByRole('button', { name: 'Open a terminal on dev-server' })

    fireEvent.click(chip)
    expect(chip).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByRole('dialog', { name: 'Open a terminal on dev-server' })).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog', { name: 'Open a terminal on dev-server' })).toBeNull()
    expect(chip).toHaveAttribute('aria-expanded', 'false')
    expect(chip).toHaveFocus()

    fireEvent.click(chip)
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.queryByRole('dialog', { name: 'Open a terminal on dev-server' })).toBeNull()
    expect(chip).toHaveFocus()

    // A second press on the chip closes the menu it opened.
    fireEvent.click(chip)
    fireEvent.pointerDown(chip)
    fireEvent.click(chip)
    expect(screen.queryByRole('dialog', { name: 'Open a terminal on dev-server' })).toBeNull()
  })

  it('hands Open to App with the chosen connection, every time anew (issue #314)', () => {
    const onOpenHost = vi.fn()
    render(
      <TaskDashboard
        tasksState={tasksState()}
        workspaces={workspaces}
        onOpenTask={vi.fn()}
        onOpenHost={onOpenHost}
        onShowWorkspaces={vi.fn()}
        now={() => NOW}
      />,
    )
    const chip = screen.getByRole('button', { name: 'Open a terminal on dev-server' })

    fireEvent.click(chip)
    fireEvent.click(screen.getByRole('button', { name: 'Open: dev-server' }))
    expect(screen.queryByRole('dialog', { name: 'Open a terminal on dev-server' })).toBeNull()
    fireEvent.click(chip)
    fireEvent.click(screen.getByRole('button', { name: 'Open: dev-server' }))

    expect(onOpenHost).toHaveBeenCalledTimes(2)
    expect(onOpenHost).toHaveBeenNthCalledWith(1, 'dev-server', 'ssh', undefined)
  })

  // Plan stage 3: a task is bound to a pane only when exactly one pane shows
  // it. With two, the card names neither and offers neither Go to pane nor a
  // third pane.
  it('goes to no pane when two panes show the same tmux session', () => {
    const twice: Workspace[] = [...workspaces, {
      id: 'more', title: 'More',
      layout: {
        direction: 'horizontal',
        children: [{ size: 100, pane: { id: 'p-infra-2', type: 'ssh_tmux', connection: 'dev-server', tmux_session: 'infra', title: 'infra 2' } }],
      },
    }]
    const onOpenTask = vi.fn()
    render(<TaskDashboard tasksState={tasksState()} workspaces={twice} onOpenTask={onOpenTask}
      onShowWorkspaces={vi.fn()} now={() => NOW} />)
    const busy = screen.getByTestId('task-card-busy-1')
    expect(busy).toHaveTextContent('tmux infra · in 2 panes')
    expect(within(busy).queryByRole('button', { name: /^(Go to pane|Open)/ })).toBeNull()
  })

  it('says when it was last updated and refreshes on request', () => {
    const state = tasksState()
    const { onShowWorkspaces } = renderDashboard(state)
    expect(screen.getByText(/Updated just now · live/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    expect(state.refresh).toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Workspaces' }))
    expect(onShowWorkspaces).toHaveBeenCalled()
  })

  it('reports a failed update without dropping the board', () => {
    renderDashboard(tasksState({ error: 'HTTP 500' }))
    expect(screen.getByRole('alert')).toHaveTextContent('Failed to update tasks: HTTP 500')
    expect(screen.getByTestId('task-card-busy-1')).toBeInTheDocument()
  })

  it('opens a new pane, goes to an existing one, and offers nothing when it cannot', () => {
    const { onOpenTask } = renderDashboard()
    fireEvent.click(within(screen.getByTestId('task-card-wait-1')).getByRole('button', { name: 'Open: panemux' }))
    expect(onOpenTask).toHaveBeenCalledWith(expect.objectContaining({ id: 'wait-1' }), { kind: 'open' })

    const busy = screen.getByTestId('task-card-busy-1')
    expect(busy).toHaveTextContent('pane infra · Remote')
    fireEvent.click(within(busy).getByRole('button', { name: 'Go to pane: payment' }))
    expect(onOpenTask).toHaveBeenLastCalledWith(
      expect.objectContaining({ id: 'busy-1' }),
      { kind: 'goto', pane: { paneId: 'p-infra', paneTitle: 'infra', workspaceId: 'remote', workspaceTitle: 'Remote' } },
    )

    const idle = screen.getByTestId('task-card-idle-1')
    expect(idle).toHaveTextContent('outside tmux · not in a panemux pane')
    expect(within(idle).queryByRole('button', { name: /Open|Go to/ })).not.toBeInTheDocument()
  })

  // Issue #254: an agent outside tmux names its pane through PANEMUX_PANE_ID.
  it('goes to the local or ssh pane an agent outside tmux runs in', () => {
    const onOpenTask = vi.fn()
    const outside = (id: string, paneId: string, host = '') =>
      task({ id, host, state: 'busy', cwd: `/workspace/user/${id}`, location: { kind: 'outside', pane_id: paneId, attachable: false } })
    render(
      <TaskDashboard
        tasksState={tasksState({
          data: {
            hosts: response.hosts,
            tasks: [outside('here', 'p-shell'), outside('there', 'p-dev', 'dev-server'), outside('gone', 'pane-closed')],
          },
        })}
        workspaces={[{
          id: 'main',
          title: 'Main',
          layout: {
            direction: 'horizontal',
            children: [
              { size: 50, pane: { id: 'p-shell', type: 'local', title: 'shell' } },
              { size: 50, pane: { id: 'p-dev', type: 'ssh', connection: 'dev-server' } },
            ],
          },
        }]}
        onOpenTask={onOpenTask}
        onShowWorkspaces={vi.fn()}
        now={() => NOW}
      />,
    )

    const here = screen.getByTestId('task-card-here')
    expect(here).toHaveTextContent('pane shell · Main')
    fireEvent.click(within(here).getByRole('button', { name: 'Go to pane: here' }))
    expect(onOpenTask).toHaveBeenLastCalledWith(
      expect.objectContaining({ id: 'here' }),
      { kind: 'goto', pane: { paneId: 'p-shell', paneTitle: 'shell', workspaceId: 'main', workspaceTitle: 'Main' } },
    )

    expect(screen.getByTestId('task-card-there')).toHaveTextContent('pane p-dev · Main')

    const gone = screen.getByTestId('task-card-gone')
    expect(gone).toHaveTextContent('outside tmux · its pane is in no workspace')
    expect(within(gone).queryByRole('button', { name: /Open|Go to/ })).not.toBeInTheDocument()
  })

  it('links the branch and pull request of a task', () => {
    renderDashboard()
    const busy = screen.getByTestId('task-card-busy-1')
    expect(busy).toHaveTextContent('payment ⎇ PAY-418-retry')
    const link = within(busy).getByRole('link', { name: 'PR #87' })
    expect(link).toHaveAttribute('href', 'https://github.com/example-org/payment/pull/87')
    expect(link).toHaveAttribute('target', '_blank')
  })

  it('links the issues the pull request closes and the references of a task in a new tab', () => {
    renderDashboard()
    const busy = screen.getByTestId('task-card-busy-1')
    const expected: [string, string][] = [
      ['Issue #252', 'https://github.com/example-org/payment/issues/252'],
      ['Issue example-org/infra#9', 'https://github.com/example-org/infra/issues/9'],
      ['PAY-418', 'https://jira.example.com/browse/PAY-418'],
      ['OPS-77', 'https://jira.example.com/browse/OPS-77'],
    ]
    for (const [name, href] of expected) {
      const link = within(busy).getByRole('link', { name })
      expect(link).toHaveAttribute('href', href)
      expect(link).toHaveAttribute('target', '_blank')
      expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    }

    fireEvent.click(busy)
    const detail = screen.getByRole('complementary', { name: 'Task details' })
    expect(within(detail).getByRole('link', { name: '#252' })).toHaveAttribute(
      'href', 'https://github.com/example-org/payment/issues/252',
    )
    expect(within(detail).getByRole('link', { name: 'example-org/infra#9' })).toHaveAttribute('target', '_blank')
    expect(detail).toHaveTextContent('closed by the pull request')
    expect(detail).toHaveTextContent('References')
    expect(within(detail).getByRole('link', { name: 'PAY-418' })).toHaveAttribute(
      'href', 'https://jira.example.com/browse/PAY-418',
    )
    expect(within(detail).getByRole('link', { name: 'OPS-77' })).toHaveAttribute('target', '_blank')
    expect(detail).toHaveTextContent('from the branch name or pull request title')

    // A task with neither shows no row for them.
    expect(within(screen.getByTestId('task-card-wait-1')).queryByRole('link', { name: /^(Issue |PAY-|OPS-)/ }))
      .not.toBeInTheDocument()
    fireEvent.click(screen.getByTestId('task-card-stop-1'))
    expect(detail).not.toHaveTextContent('closed by the pull request')
    expect(detail).not.toHaveTextContent('from the branch name')
  })

  it('shows the selected task in the detail panel', () => {
    renderDashboard()
    const detail = screen.getByRole('complementary', { name: 'Task details' })
    expect(detail).toHaveTextContent('Select a task to see its details.')

    fireEvent.click(screen.getByRole('button', { name: 'panemux' }))
    expect(detail).toHaveTextContent('Waiting for input: input needed · for 3m')
    expect(within(detail).getByRole('heading', { level: 2 })).toHaveTextContent('panemux')
    expect(detail).toHaveTextContent('none yet (Open creates one)')
    expect(within(detail).getByRole('button', { name: 'Open: panemux' })).toBeInTheDocument()

    fireEvent.click(screen.getByTestId('task-card-stop-1'))
    expect(detail).toHaveTextContent('No running process handles this session.')
    expect(detail).toHaveTextContent('Cannot open in a pane: not running.')

    fireEvent.click(screen.getByTestId('task-card-busy-1'))
    expect(within(detail).getByRole('link', { name: '#87' })).toBeInTheDocument()
    expect(detail).toHaveTextContent('Workspace')

    fireEvent.click(screen.getByRole('button', { name: 'Close task details' }))
    expect(detail).toHaveAttribute('data-open', 'false')
  })

  it('does not select a card when its link or open button is used', () => {
    renderDashboard()
    fireEvent.click(within(screen.getByTestId('task-card-busy-1')).getByRole('link', { name: 'PR #87' }))
    expect(screen.getByTestId('task-card-busy-1')).toHaveAttribute('data-selected', 'false')
  })

  it('filters by text and host, and splits rows by host or repository', () => {
    renderDashboard()
    fireEvent.change(screen.getByRole('searchbox', { name: 'Filter tasks' }), { target: { value: 'pay-418' } })
    expect(screen.getAllByTestId(/^task-card-/)).toHaveLength(1)

    fireEvent.change(screen.getByRole('searchbox', { name: 'Filter tasks' }), { target: { value: '' } })
    fireEvent.change(screen.getByRole('combobox', { name: 'Show host' }), { target: { value: 'dev-server' } })
    expect(screen.getAllByTestId(/^task-card-/).map((el) => el.dataset.testid)).toEqual(['task-card-busy-1'])

    fireEvent.change(screen.getByRole('combobox', { name: 'Show host' }), { target: { value: '' } })
    expect(screen.getAllByTestId(/^task-card-/)).toHaveLength(4)

    fireEvent.change(screen.getByRole('combobox', { name: 'Group tasks by' }), { target: { value: 'repo' } })
    expect(screen.getByRole('heading', { level: 2, name: 'Not in a Git repository · 4 tasks' })).toBeInTheDocument()
  })

  it("shows the note the task's agent gives on its state, and none of its own for an agent", () => {
    const runNote = 'Codex has no session of its own yet: it is waiting for its first instruction.'
    renderDashboard(tasksState({
      data: {
        hosts: [{ name: '', status: 'ok' }],
        tasks: [
          task({ id: 'codex', state: 'run', agent: 'codex', session_id: undefined, cwd: '/workspace/user/api', state_note: runNote }),
          task({ id: 'codex-busy', state: 'busy', agent: 'codex', session_id: '01a0e2b9-d054-7cc2-9278-a5e25ebcc524' }),
          task({ id: 'gemini-run', state: 'run', agent: 'gemini', session_id: undefined, actions: {} }),
          task({ id: 'stopped', state: 'stop', location: { kind: 'none', attachable: false } }),
        ],
      },
    }))
    const detail = screen.getByRole('complementary', { name: 'Task details' })
    fireEvent.click(screen.getByTestId('task-card-codex'))
    expect(within(detail).getByText(runNote)).toBeInTheDocument()
    // Without a note from the server the dashboard adds none of its own.
    fireEvent.click(screen.getByTestId('task-card-codex-busy'))
    expect(detail).not.toHaveTextContent('permission hook')
    fireEvent.click(screen.getByTestId('task-card-gemini-run'))
    expect(detail).not.toHaveTextContent('reports no detailed state')
    // What a stopped task means is the same for every agent.
    fireEvent.click(screen.getByTestId('task-card-stopped'))
    expect(detail).toHaveTextContent('No running process handles this session.')
  })

  //efficacy:exempt its note now comes from the fixture's state_note, the same text the dashboard wrote before
  it("shows a session codex's shared daemon runs as one no pane can be opened for", () => {
    renderDashboard(tasksState({
      data: {
        hosts: [{ name: '', status: 'ok' }],
        tasks: [task({
          id: 'daemon', state: 'idle', agent: 'codex', session_id: '01a0e2b9-d054-7cc2-9278-a5e25ebcc524',
          cwd: '/workspace/user/api', location: { kind: 'daemon', attachable: false },
          state_note: "This session runs in codex's shared daemon: codex was started without --no-daemon.",
        })],
      },
    }))
    const card = screen.getByTestId('task-card-daemon')
    expect(card).toHaveTextContent("codex's shared daemon · cannot open in a pane")
    expect(within(card).queryByRole('button', { name: /^Open/ })).toBeNull()
    fireEvent.click(card)
    const detail = screen.getByRole('complementary', { name: 'Task details' })
    expect(detail).toHaveTextContent('This session runs in codex\'s shared daemon')
  })

  // efficacy:exempt unchanged by this branch; the new describe block after it falls inside its line range
  it('says it is loading before the first response', () => {
    renderDashboard(tasksState({ data: null, loading: true, updatedAt: null }))
    expect(screen.getByText('Loading…')).toBeInTheDocument()
    expect(screen.getAllByText('None', { selector: '.td-empty' })).toHaveLength(5)
  })

  it('opens the hosts dialog and collects again after a host is added', async () => {
    const state = tasksState()
    const hosts = hostsState()
    render(
      <TaskDashboard
        tasksState={state}
        hostsState={hosts}
        workspaces={workspaces}
        onOpenTask={vi.fn()}
        onShowWorkspaces={vi.fn()}
        now={() => NOW}
      />,
    )

    fireEvent.click(screen.getByRole('button', { name: 'Hosts…' }))
    const dialog = screen.getByRole('dialog', { name: /Dashboard hosts/ })
    expect(hosts.load).toHaveBeenCalled()

    fireEvent.click(within(dialog).getByRole('button', { name: 'Add host' }))
    fireEvent.change(within(dialog).getByLabelText('Name'), { target: { value: 'gpu-box' } })
    await act(async () => {
      fireEvent.click(within(dialog).getByRole('button', { name: 'Save host' }))
    })

    expect(hosts.create).toHaveBeenCalledWith({ name: 'gpu-box' })
    expect(state.refresh).toHaveBeenCalled()

    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog', { name: /Dashboard hosts/ })).toBeNull()
  })
})

describe('TaskDashboard done and labels', () => {
  const recorded: TasksResponse = {
    hosts: [{ name: '', status: 'ok' }, { name: 'dev-server', status: 'ok' }],
    tasks: [
      task({ id: 'busy-done', state: 'busy', cwd: '/workspace/user/alpha', done: true, labels: ['payment', 'sprint-42'] }),
      task({ id: 'stop-done', state: 'stop', cwd: '/workspace/user/beta', done: true,
        location: { kind: 'none', attachable: false } }),
      task({ id: 'stop-open', state: 'stop', host: 'dev-server', cwd: '/remote/home/demo/gamma', labels: ['sprint-42'],
        location: { kind: 'none', attachable: false } }),
      task({ id: 'codex', state: 'run', agent: 'codex', session_id: undefined, cwd: '/workspace/user/delta' }),
      task({ id: 'codex-with-session', state: 'idle', session_id: 'bbbbbbbb-0000', cwd: '/workspace/user/epsilon' }),
    ],
  }
  const detail = () => screen.getByRole('complementary', { name: 'Task details' })
  const cardIds = () => screen.queryAllByTestId(/^task-card-/).map((el) => el.dataset.testid?.replace('task-card-', ''))

  it('hides the Done column and the tasks in it until asked to show them', () => {
    renderDashboard(tasksState({ data: recorded }))
    expect(screen.queryByRole('region', { name: 'Done' })).not.toBeInTheDocument()
    expect(cardIds()).toEqual(['busy-done', 'codex-with-session', 'codex', 'stop-open'])

    fireEvent.click(screen.getByRole('checkbox', { name: 'Show done' }))
    const done = screen.getByRole('region', { name: 'Done' })
    expect(within(done).getByTestId('task-card-stop-done')).toBeInTheDocument()
    expect(within(done).getByRole('heading', { level: 2 })).toHaveTextContent('Done1')
    expect(within(screen.getByRole('region', { name: 'Stopped' })).queryByTestId('task-card-stop-done')).toBeNull()
  })

  it('keeps a running task marked done in its state column, marked as done', () => {
    renderDashboard(tasksState({ data: recorded }))
    const card = within(screen.getByRole('region', { name: 'Working' })).getByTestId('task-card-busy-done')
    expect(within(card).getByText('Done')).toBeInTheDocument()
  })

  it('shows labels on the card', () => {
    renderDashboard(tasksState({ data: recorded }))
    const labels = within(screen.getByTestId('task-card-busy-done')).getByRole('list', { name: 'Labels' })
    expect(within(labels).getAllByRole('listitem').map((el) => el.textContent)).toEqual(['payment', 'sprint-42'])
    expect(within(screen.getByTestId('task-card-codex')).queryByRole('list', { name: 'Labels' })).toBeNull()
  })

  it('filters by label and splits rows by label, a task with two labels in each', () => {
    renderDashboard(tasksState({ data: recorded }))
    const labelFilter = screen.getByRole('combobox', { name: 'Show label' })
    expect(within(labelFilter).getAllByRole('option').map((el) => el.textContent)).toEqual(['All', 'payment', 'sprint-42'])

    fireEvent.change(labelFilter, { target: { value: 'sprint-42' } })
    expect(cardIds()).toEqual(['busy-done', 'stop-open'])
    fireEvent.change(labelFilter, { target: { value: 'payment' } })
    expect(cardIds()).toEqual(['busy-done'])

    fireEvent.change(labelFilter, { target: { value: '\u0000all' } })
    fireEvent.change(screen.getByRole('combobox', { name: 'Group tasks by' }), { target: { value: 'label' } })
    for (const title of ['payment', 'sprint-42']) {
      expect(within(screen.getByRole('region', { name: `${title} — Working` })).getByTestId('task-card-busy-done')).toBeInTheDocument()
    }
    expect(screen.getByRole('region', { name: 'No label — Running / unknown' })).toBeInTheDocument()
  })

  it('marks a task done only after it is confirmed', async () => {
    const saveRecord = vi.fn().mockResolvedValue(null)
    renderDashboard(tasksState({ data: recorded, saveRecord }))
    fireEvent.click(screen.getByTestId('task-card-stop-open'))

    fireEvent.click(within(detail()).getByRole('button', { name: 'Mark done' }))
    expect(saveRecord).not.toHaveBeenCalled()
    expect(detail()).toHaveTextContent(
      "Mark this task done? It moves to the Done column, which is hidden until 'Show done' is checked.",
    )
    fireEvent.click(within(detail()).getByRole('button', { name: 'Cancel' }))
    expect(detail()).not.toHaveTextContent('Mark this task done?')
    expect(saveRecord).not.toHaveBeenCalled()

    fireEvent.click(within(detail()).getByRole('button', { name: 'Mark done' }))
    await act(async () => {
      fireEvent.click(within(detail()).getByRole('button', { name: 'Confirm: mark done' }))
    })
    expect(saveRecord).toHaveBeenCalledWith(expect.objectContaining({ id: 'stop-open' }), { done: true, labels: ['sprint-42'] })
    expect(detail()).not.toHaveTextContent('Mark this task done?')
  })

  it('marks a done task not done without asking', async () => {
    const saveRecord = vi.fn().mockResolvedValue(null)
    renderDashboard(tasksState({ data: recorded, saveRecord }))
    fireEvent.click(screen.getByTestId('task-card-busy-done'))
    expect(within(detail()).queryByRole('button', { name: 'Mark done' })).toBeNull()

    await act(async () => {
      fireEvent.click(within(detail()).getByRole('button', { name: 'Mark not done' }))
    })
    expect(saveRecord).toHaveBeenCalledWith(expect.objectContaining({ id: 'busy-done' }),
      { done: false, labels: ['payment', 'sprint-42'] })
  })

  //efficacy:exempt untouched by #310: the label-suggestion helpers added below it fall into this case's line range
  it('adds and removes labels in the detail panel', async () => {
    const saveRecord = vi.fn().mockResolvedValue(null)
    renderDashboard(tasksState({ data: recorded, saveRecord }))
    fireEvent.click(screen.getByTestId('task-card-busy-done'))

    const input = within(detail()).getByRole('textbox', { name: 'Add a label' })
    const add = within(detail()).getByRole('button', { name: 'Add' })
    expect(add).toBeDisabled()
    fireEvent.change(input, { target: { value: '   ' } })
    expect(add).toBeDisabled()

    fireEvent.change(input, { target: { value: ' infra ' } })
    await act(async () => {
      fireEvent.click(add)
    })
    expect(saveRecord).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'busy-done' }),
      { done: true, labels: ['payment', 'sprint-42', 'infra'] })
    expect(input).toHaveValue('')

    await act(async () => {
      fireEvent.click(within(detail()).getByRole('button', { name: 'Remove label payment' }))
    })
    expect(saveRecord).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'busy-done' }),
      { done: true, labels: ['sprint-42'] })
  })

  // Labels used before (issue #310): the record file's labels, offered under
  // Add a label without the ones the task already has.
  const withKnown: TasksResponse = { ...recorded, known_labels: ['infra', 'payment', 'Release-1.4', 'research', 'sprint-42'] }
  const usedBefore = () => within(detail()).queryByRole('group', { name: 'Used before:' })
  const suggested = () =>
    within(usedBefore() as HTMLElement).getAllByRole('button').map((b) => b.getAttribute('aria-label'))

  it('offers the labels used before that the task does not have, and adds one on a click', async () => {
    const saveRecord = vi.fn().mockResolvedValue(null)
    renderDashboard(tasksState({ data: withKnown, saveRecord }))
    fireEvent.click(screen.getByTestId('task-card-busy-done'))
    expect(suggested()).toEqual(['Add label infra', 'Add label Release-1.4', 'Add label research'])

    const input = within(detail()).getByRole('textbox', { name: 'Add a label' })
    fireEvent.change(input, { target: { value: 'rE' } })
    expect(suggested()).toEqual(['Add label Release-1.4', 'Add label research'])

    await act(async () => {
      fireEvent.click(within(detail()).getByRole('button', { name: 'Add label research' }))
    })
    expect(saveRecord).toHaveBeenLastCalledWith(expect.objectContaining({ id: 'busy-done' }),
      { done: true, labels: ['payment', 'sprint-42', 'research'] })
    expect(input).toHaveValue('')
  })

  it('says when no label used before matches what was typed', () => {
    renderDashboard(tasksState({ data: withKnown }))
    fireEvent.click(screen.getByTestId('task-card-busy-done'))
    fireEvent.change(within(detail()).getByRole('textbox', { name: 'Add a label' }), { target: { value: ' zzz ' } })
    expect(usedBefore()).toHaveTextContent('No label used before contains “zzz”. Add records it as a new label.')
    expect(within(detail()).getByRole('button', { name: 'Add' })).toBeEnabled()
  })

  it('says when every label used before is on the task', () => {
    renderDashboard(tasksState({ data: { ...recorded, known_labels: ['payment', 'sprint-42'] } }))
    fireEvent.click(screen.getByTestId('task-card-busy-done'))
    expect(usedBefore()).toHaveTextContent('Every label used before is on this task.')
    expect(within(usedBefore() as HTMLElement).queryAllByRole('button')).toEqual([])
  })

  //efficacy:exempt pins that nothing new appears without known_labels, as before this branch
  it('offers no labels used before when there are none', () => {
    renderDashboard(tasksState({ data: recorded }))
    fireEvent.click(screen.getByTestId('task-card-busy-done'))
    expect(usedBefore()).toBeNull()
  })

  //efficacy:exempt pins that a records_error dashboard keeps the input it had before this branch
  it('offers no labels used before when the record file could not be read, and still takes a label', () => {
    renderDashboard(tasksState({ data: { ...withKnown, records_error: 'parsing task record file: bad' } }))
    fireEvent.click(screen.getByTestId('task-card-busy-done'))
    expect(usedBefore()).toBeNull()
    expect(within(detail()).getByRole('textbox', { name: 'Add a label' })).toBeEnabled()
  })

  //efficacy:exempt pins that the label filter is unchanged by known_labels
  it('keeps the label filter to the labels on the board', () => {
    renderDashboard(tasksState({ data: withKnown }))
    const options = Array.from((screen.getByRole('combobox', { name: 'Show label' }) as HTMLSelectElement).options)
    expect(options.map((o) => o.value)).not.toContain('research')
    expect(options.map((o) => o.value)).not.toContain('infra')
  })

  it('offers the labels used before in the New task dialog', () => {
    renderDashboard(tasksState({ data: withKnown }))
    fireEvent.click(screen.getByRole('button', { name: 'New task' }))
    const dialog = screen.getByRole('dialog', { name: 'New task' })
    expect(within(within(dialog).getByRole('group', { name: 'Used before:' })).getAllByRole('button')
      .map((b) => b.textContent)).toEqual(['+ infra', '+ payment', '+ Release-1.4', '+ research', '+ sprint-42'])
  })

  // Working directory suggestions (issue #311): the directories the board's
  // tasks on the chosen host ran in.
  it('offers the directories the chosen host’s tasks ran in, in the New task dialog', () => {
    renderDashboard(tasksState())
    fireEvent.click(screen.getByRole('button', { name: 'New task' }))
    const dialog = screen.getByRole('dialog', { name: 'New task' })
    fireEvent.click(within(dialog).getByRole('combobox', { name: 'Working directory' }))
    const paths = within(within(dialog).getByRole('listbox', { name: 'Recent on Local' }))
      .getAllByRole('option').map((o) => o.querySelector('.td-workdir-path')?.textContent)
    expect(paths).toEqual(expect.arrayContaining(['/workspace/user/panemux', '/workspace/user/old']))
    expect(paths).not.toContain('/remote/home/demo/payment')
  })

  it('shows why a save failed and keeps what was typed', async () => {
    const saveRecord = vi.fn().mockResolvedValue('invalid task record: label is longer than 32 characters')
    renderDashboard(tasksState({ data: recorded, saveRecord }))
    fireEvent.click(screen.getByTestId('task-card-stop-open'))

    const input = within(detail()).getByRole('textbox', { name: 'Add a label' })
    fireEvent.change(input, { target: { value: 'x'.repeat(40) } })
    await act(async () => {
      fireEvent.submit(input)
    })
    expect(within(detail()).getByRole('alert')).toHaveTextContent('Could not save: invalid task record: label is longer')
    expect(input).toHaveValue('x'.repeat(40))
  })

  it('offers neither done nor labels for a task without a session id', () => {
    renderDashboard(tasksState({ data: recorded }))
    fireEvent.click(screen.getByTestId('task-card-codex'))
    expect(within(detail()).queryByRole('button', { name: 'Mark done' })).toBeNull()
    expect(within(detail()).queryByRole('textbox', { name: 'Add a label' })).toBeNull()
    expect(detail()).toHaveTextContent('Only a task with a session ID can be marked done or labeled.')
  })

  it('reports a record file the server could not read', () => {
    renderDashboard(tasksState({ data: { ...recorded, records_error: 'parsing task record file: bad' } }))
    expect(screen.getByRole('alert')).toHaveTextContent('Done and labels could not be loaded: parsing task record file: bad')
  })

  it('reports summaries the server could not save', () => {
    renderDashboard(
      tasksState({ data: { ...recorded, summaries_enabled: true, summaries_error: 'reading task summary file: denied' } }),
    )
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Summaries will not be kept after panemux restarts: reading task summary file: denied',
    )
  })

  it('says where a task goes when it is marked done', () => {
    renderDashboard(tasksState({ data: recorded }))
    const confirmText = (id: string) => {
      fireEvent.click(screen.getByTestId(`task-card-${id}`))
      fireEvent.click(within(detail()).getByRole('button', { name: 'Mark done' }))
      const text = detail().querySelector('.td-confirm span')?.textContent
      fireEvent.click(within(detail()).getByRole('button', { name: 'Cancel' }))
      return text
    }

    expect(confirmText('codex-with-session')).toBe(
      'Mark this task done? It stays in its column while it runs, and moves to Done when it stops.',
    )
    fireEvent.click(screen.getByRole('checkbox', { name: 'Show done' }))
    expect(confirmText('stop-open')).toBe('Mark this task done? It moves to the Done column.')
  })

  it('keeps a save that finishes after another task is selected to the task it was for', async () => {
    let finish: (value: string | null) => void = () => {}
    const saveRecord = vi.fn().mockImplementation(() => new Promise<string | null>((resolve) => { finish = resolve }))
    renderDashboard(tasksState({ data: recorded, saveRecord }))

    fireEvent.click(screen.getByTestId('task-card-stop-open'))
    fireEvent.change(within(detail()).getByRole('textbox', { name: 'Add a label' }), { target: { value: 'lbl' } })
    fireEvent.click(within(detail()).getByRole('button', { name: 'Add' }))

    fireEvent.click(screen.getByTestId('task-card-codex-with-session'))
    expect(within(detail()).getByRole('button', { name: 'Mark done' })).toBeEnabled()
    fireEvent.change(within(detail()).getByRole('textbox', { name: 'Add a label' }), { target: { value: 'typing' } })

    await act(async () => {
      finish('disk full')
    })
    expect(within(detail()).queryByRole('alert')).toBeNull()
    expect(within(detail()).getByRole('textbox', { name: 'Add a label' })).toHaveValue('typing')
  })

  it('splits rows by a label named like an inherited object property', () => {
    renderDashboard(tasksState({
      data: { ...recorded, tasks: [task({ id: 'proto', state: 'busy', labels: ['__proto__', 'constructor'] })] },
    }))
    fireEvent.change(screen.getByRole('combobox', { name: 'Group tasks by' }), { target: { value: 'label' } })
    for (const title of ['__proto__', 'constructor']) {
      expect(within(screen.getByRole('region', { name: `${title} — Working` })).getByTestId('task-card-proto')).toBeInTheDocument()
    }
  })
})

describe('TaskDashboard new tasks and resume', () => {
  const NEW_ID = 'ssh:dev-server:claude:0f0e0d0c-0b0a-4908-8706-050403020100'
  const STOPPED_SID = '5d7e3a90-1b2c-4d3e-8f40-51627384a5b6'
  const stopped = task({
    id: 'local:claude:' + STOPPED_SID, session_id: STOPPED_SID, state: 'stop', cwd: '/workspace/user/old',
    location: { kind: 'none', attachable: false }, actions: { resume: { status: 'available' }, summary: { status: 'available' } },
  })
  const base: TasksResponse = { agents, hosts: response.hosts, tasks: [stopped, ...response.tasks] }
  const launchedTask = task({
    id: NEW_ID, host: 'dev-server', session_id: '0f0e0d0c-0b0a-4908-8706-050403020100', state: 'busy',
    cwd: '/remote/home/demo/new', location: { kind: 'tmux', tmux_session: 'task-0f0e0d0c', attachable: true },
  })
  const detail = () => screen.getByRole('complementary', { name: 'Task details' })

  function renderWithRerender(state: TasksState) {
    const view = (s: TasksState) => (
      <TaskDashboard tasksState={s} workspaces={workspaces} onOpenTask={vi.fn()} onShowWorkspaces={vi.fn()} now={() => NOW} />
    )
    const { rerender } = render(view(state))
    return (next: TasksState) => rerender(view(next))
  }

  async function startTask(labels = '', agent = 'claude') {
    fireEvent.click(screen.getByRole('button', { name: 'New task' }))
    const dialog = screen.getByRole('dialog', { name: 'New task' })
    fireEvent.change(within(dialog).getByLabelText('Host'), { target: { value: 'dev-server' } })
    fireEvent.change(within(dialog).getByLabelText('Agent'), { target: { value: agent } })
    fireEvent.change(within(dialog).getByLabelText('Working directory'), { target: { value: '/remote/home/demo/new' } })
    fireEvent.change(within(dialog).getByLabelText('Labels'), { target: { value: labels } })
    fireEvent.change(within(dialog).getByLabelText('First instruction'), { target: { value: 'go' } })
    await act(async () => {
      fireEvent.click(within(dialog).getByRole('button', { name: 'Start' }))
    })
  }

  it('starts a task, says it is waiting for it, and selects it once it is listed', async () => {
    const launch = vi.fn().mockResolvedValue({
      ok: true, launched: { id: NEW_ID, session_id: launchedTask.session_id, tmux_session: 'task-0f0e0d0c' },
    })
    const state = tasksState({ data: base, launch })
    const rerender = renderWithRerender(state)

    await startTask('infra')

    expect(launch).toHaveBeenCalledWith({
      host: 'dev-server', agent: 'claude', cwd: '/remote/home/demo/new', prompt: 'go', labels: ['infra'],
    })
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getByRole('status').textContent).toBe(
      'Started tmux task-0f0e0d0c on dev-server. It is selected here once claude has started.',
    )
    expect(screen.queryByRole('heading', { level: 2, name: 'new' })).toBeNull()

    rerender({ ...state, data: { ...base, tasks: [...base.tasks, launchedTask] } })

    expect(screen.getByTestId(`task-card-${NEW_ID}`).dataset.selected).toBe('true')
    expect(within(detail()).getByText('tmux task-0f0e0d0c')).toBeTruthy()
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('selects a codex task by its tmux session, first before it has a session and again once it has one', async () => {
    const launch = vi.fn().mockResolvedValue({
      ok: true, launched: { tmux_session: 'task-0a1b2c3d', pending_labels: ['infra'] },
    })
    const state = tasksState({ data: base, launch })
    const rerender = renderWithRerender(state)
    await startTask('infra', 'codex')

    expect(launch).toHaveBeenCalledWith({
      host: 'dev-server', agent: 'codex', cwd: '/remote/home/demo/new', prompt: 'go', labels: ['infra'],
    })
    expect(screen.getByRole('status').textContent).toBe(
      'Started tmux task-0a1b2c3d on dev-server. It is selected here once codex has started; ' +
        'its labels are recorded once codex has started its session.',
    )

    const inSession = { kind: 'tmux' as const, tmux_session: 'task-0a1b2c3d', attachable: true }
    const starting = task({
      id: 'ssh:dev-server:codex:pid-41', host: 'dev-server', agent: 'codex', session_id: undefined, state: 'run',
      cwd: '/remote/home/demo/new', location: inSession,
    })
    rerender({ ...state, data: { ...base, tasks: [...base.tasks, starting] } })
    expect(screen.getByTestId(`task-card-${starting.id}`).dataset.selected).toBe('true')
    expect(screen.getByRole('status')).toBeTruthy()

    const started = task({
      id: 'ssh:dev-server:codex:01a0e2b9-d054-7cc2-9278-a5e25ebcc524', host: 'dev-server', agent: 'codex',
      session_id: '01a0e2b9-d054-7cc2-9278-a5e25ebcc524', state: 'busy', cwd: '/remote/home/demo/new', location: inSession,
    })
    rerender({ ...state, data: { ...base, tasks: [...base.tasks, started] } })
    expect(screen.getByTestId(`task-card-${started.id}`).dataset.selected).toBe('true')
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('finishes a launch of an agent without collection with external attach guidance instead of waiting', async () => {
    const agy = { id: 'agy', display_name: 'Antigravity CLI', capabilities: ['detect', 'launch', 'resume', 'board'], notes: {} }
    const data = { ...base, agents: [agy, ...agents] }
    const launch = vi.fn().mockResolvedValue({
      ok: true, launched: { tmux_session: 'task-0a1b2c3d', pending_labels: ['infra'] },
    })
    const state = tasksState({ data, launch })
    const rerender = renderWithRerender(state)
    await startTask('infra', 'agy')

    expect(launch).toHaveBeenCalledWith({
      host: 'dev-server', agent: 'agy', cwd: '/remote/home/demo/new', prompt: 'go', labels: ['infra'],
    })
    const message = 'Started tmux task-0a1b2c3d on dev-server. panemux does not yet collect agy tasks, so this task ' +
      'will not appear here and its labels cannot be recorded. Attach to it outside panemux on that host with: ' +
      'tmux attach -t task-0a1b2c3d.'
    expect(screen.getByRole('status').textContent).toBe(message)

    rerender({ ...state, data: { ...data, tasks: [...data.tasks] } })
    expect(screen.getByRole('status').textContent).toBe(message)
  })

  it('waits for a launched agy task once agy declares collection', async () => {
    const agy = { id: 'agy', display_name: 'Antigravity CLI', capabilities: ['detect', 'collect', 'launch', 'resume', 'board'], notes: {} }
    const data = { ...base, agents: [agy, ...agents] }
    const launch = vi.fn().mockResolvedValue({
      ok: true, launched: { tmux_session: 'task-0a1b2c3d', pending_labels: ['infra'] },
    })
    const state = tasksState({ data, launch })
    renderDashboard(state)
    await startTask('infra', 'agy')

    expect(screen.getByRole('status').textContent).toBe(
      'Started tmux task-0a1b2c3d on dev-server. It is selected here once agy has started; ' +
        'its labels are recorded once agy has started its session.',
    )
  })

  it('stops waiting for a started task once another is selected', async () => {
    const launch = vi.fn().mockResolvedValue({
      ok: true, launched: { id: NEW_ID, session_id: launchedTask.session_id, tmux_session: 'task-0f0e0d0c' },
    })
    const state = tasksState({ data: base, launch })
    const rerender = renderWithRerender(state)
    await startTask()

    fireEvent.click(screen.getByTestId('task-card-wait-1'))
    rerender({ ...state, data: { ...base, tasks: [...base.tasks, launchedTask] } })

    expect(screen.getByTestId('task-card-wait-1').dataset.selected).toBe('true')
    expect(screen.getByTestId(`task-card-${NEW_ID}`).dataset.selected).toBe('false')
  })

  it('reports labels that could not be saved for a task that did start', async () => {
    const launch = vi.fn().mockResolvedValue({
      ok: true,
      launched: { id: NEW_ID, session_id: launchedTask.session_id, tmux_session: 'task-0f0e0d0c', records_error: 'parse tasks.json' },
    })
    renderDashboard(tasksState({ data: base, launch }))

    await startTask('infra')

    expect(screen.getByRole('alert').textContent).toBe('The task started, but its labels could not be saved: parse tasks.json')
  })

  it('offers Resume where the task has it, and disables it with the reason where it is unavailable', () => {
    renderDashboard(tasksState({ data: base }))

    expect(within(screen.getByTestId(`task-card-${stopped.id}`)).getByRole('button', { name: 'Resume: old' })).toBeEnabled()
    // The running tasks offer no resume at all.
    for (const id of ['wait-1', 'run-1']) {
      expect(within(screen.getByTestId(`task-card-${id}`)).queryByRole('button', { name: /^Resume/ })).toBeNull()
    }
    // stop-1's session id is not one claude resumes: the server says so.
    expect(within(screen.getByTestId('task-card-stop-1')).getByRole('button', { name: /^Resume/ })).toBeDisabled()
    fireEvent.click(screen.getByTestId('task-card-stop-1'))
    expect(within(detail()).getByRole('button', { name: /^Resume/ })).toBeDisabled()
    expect(detail()).toHaveTextContent('Resume is not available: the session ID is not one claude resumes.')
  })

  it('disables Resume where the host has no CLI for the agent, and offers none where the agent does not declare it', () => {
    const cliMissing = task({
      id: 'ssh:dev-server:codex:01a0e2b9-d054-7cc2-9278-a5e25ebcc524', host: 'dev-server', agent: 'codex',
      session_id: '01a0e2b9-d054-7cc2-9278-a5e25ebcc524', state: 'stop', cwd: '/remote/home/demo/api',
      location: { kind: 'none', attachable: false },
      actions: { resume: { status: 'unavailable', reason: 'cli_missing' }, summary: { status: 'available' } },
    })
    const partial = task({
      id: 'local:cursor:c1', agent: 'cursor', session_id: 'c1', state: 'stop', cwd: '/workspace/user/web',
      location: { kind: 'none', attachable: false }, actions: {},
    })
    renderDashboard(tasksState({ data: { ...base, tasks: [cliMissing, partial] } }))

    expect(within(screen.getByTestId(`task-card-${cliMissing.id}`)).getByRole('button', { name: 'Resume: api' })).toBeDisabled()
    fireEvent.click(screen.getByTestId(`task-card-${cliMissing.id}`))
    expect(detail()).toHaveTextContent('Resume is not available: its CLI is not installed on the host.')

    expect(within(screen.getByTestId(`task-card-${partial.id}`)).queryByRole('button', { name: /^Resume/ })).toBeNull()
    fireEvent.click(screen.getByTestId(`task-card-${partial.id}`))
    expect(within(detail()).queryByRole('button', { name: /^Resume/ })).toBeNull()
    expect(detail()).not.toHaveTextContent('Resume is not available')
  })

  it('shows a task of an agent the registry does not know as such, and offers no action on it', () => {
    const stranger = task({
      id: 'local:aider:x1', agent: 'aider', session_id: 'x1', state: 'stop', cwd: '/workspace/user/tools',
      location: { kind: 'none', attachable: false }, actions: {},
    })
    renderDashboard(tasksState({ data: { ...base, tasks: [stranger], summaries_enabled: true } }))

    const card = screen.getByTestId(`task-card-${stranger.id}`)
    expect(card).toHaveTextContent('aider (unknown agent)')
    expect(within(card).queryByRole('button', { name: /^Resume/ })).toBeNull()
    fireEvent.click(card)
    expect(detail()).toHaveTextContent('panemux does not know the agent aider, so the dashboard offers only its pane on its tasks.')
    expect(within(detail()).queryByRole('button', { name: /^(Resume|Summarize)/ })).toBeNull()
  })

  it('offers neither Mark done nor labels on a task of an unknown agent, but keeps its pane actions', () => {
    const stranger = task({
      id: 'local:aider:x2', agent: 'aider', session_id: 'x2', state: 'idle', cwd: '/workspace/user/tools',
      summary: { state: 'ready', text: 'Nothing left.', done_candidate: true },
      actions: {},
    })
    renderDashboard(tasksState({ data: { ...base, tasks: [stranger] } }))

    const card = screen.getByTestId(`task-card-${stranger.id}`)
    expect(within(card).getByRole('button', { name: 'Open: tools' })).toBeEnabled()
    fireEvent.click(card)
    expect(within(detail()).getByRole('button', { name: 'Open: tools' })).toBeEnabled()
    expect(within(detail()).queryByRole('button', { name: /^Mark (not )?done/ })).toBeNull()
    expect(within(detail()).queryByRole('textbox', { name: 'Add a label' })).toBeNull()
    expect(detail()).not.toHaveTextContent('a candidate for Mark done')
    expect(detail()).toHaveTextContent('panemux does not know the agent aider, so its tasks cannot be marked done or labeled.')
  })

  //efficacy:exempt only its fixture gains the resume action the server sends; resuming codex is unchanged
  it('offers Resume on a stopped codex task', async () => {
    const codexStopped = task({
      id: 'local:codex:01a0e2b9-d054-7cc2-9278-a5e25ebcc524', agent: 'codex', session_id: '01a0e2b9-d054-7cc2-9278-a5e25ebcc524',
      state: 'stop', cwd: '/workspace/user/api', location: { kind: 'none', attachable: false },
      actions: { resume: { status: 'available' } },
    })
    const resume = vi.fn().mockResolvedValue({
      ok: true, launched: { id: codexStopped.id, session_id: codexStopped.session_id, tmux_session: 'task-5ebcc524' },
    })
    renderDashboard(tasksState({ data: { ...base, tasks: [...base.tasks, codexStopped] }, resume }))

    await act(async () => {
      fireEvent.click(within(screen.getByTestId(`task-card-${codexStopped.id}`)).getByRole('button', { name: 'Resume: api' }))
    })

    expect(resume).toHaveBeenCalledWith(codexStopped)
  })

  it('resumes from the card and the detail panel, and selects the task', async () => {
    let finish: (value: unknown) => void = () => {}
    const resume = vi.fn().mockImplementation(() => new Promise((resolve) => { finish = resolve }))
    renderDashboard(tasksState({ data: base, resume }))

    fireEvent.click(within(screen.getByTestId(`task-card-${stopped.id}`)).getByRole('button', { name: /^Resume/ }))

    expect(resume).toHaveBeenCalledWith(stopped)
    expect(within(screen.getByTestId(`task-card-${stopped.id}`)).getByRole('button', { name: /^Resume/ })).toBeDisabled()
    await act(async () => {
      finish({ ok: true, launched: { id: stopped.id, session_id: STOPPED_SID, tmux_session: 'task-5d7e3a90' } })
    })
    expect(screen.getByTestId(`task-card-${stopped.id}`).dataset.selected).toBe('true')

    resume.mockResolvedValue({ ok: true, launched: { id: stopped.id, session_id: STOPPED_SID, tmux_session: 'task-5d7e3a90' } })
    await act(async () => {
      fireEvent.click(within(detail()).getByRole('button', { name: /^Resume/ }))
    })
    expect(resume).toHaveBeenCalledTimes(2)
  })

  // Each resume in flight is its own: resuming a second task must not let
  // the first one be resumed again while its request is still running.
  //efficacy:exempt only its fixture gains the resume action the server sends; resumes in flight are unchanged
  it('keeps every resume in flight disabled until its own request finishes', async () => {
    const other = task({
      id: 'local:claude:6e8f4b01-2c3d-4e4f-9a51-627384a5b6c7', session_id: '6e8f4b01-2c3d-4e4f-9a51-627384a5b6c7',
      state: 'stop', cwd: '/workspace/user/other', location: { kind: 'none', attachable: false },
      actions: { resume: { status: 'available' } },
    })
    const finishers = new Map<string, (value: unknown) => void>()
    const resume = vi.fn().mockImplementation((t: Task) => new Promise((resolve) => { finishers.set(t.id, resolve) }))
    renderDashboard(tasksState({ data: { ...base, tasks: [stopped, other, ...response.tasks] }, resume }))
    const button = (t: Task) => within(screen.getByTestId(`task-card-${t.id}`)).getByRole('button', { name: /^Resume/ })

    fireEvent.click(button(stopped))
    fireEvent.click(button(other))
    expect(button(stopped)).toBeDisabled()
    expect(button(other)).toBeDisabled()

    await act(async () => {
      finishers.get(other.id)!({ ok: true, launched: { id: other.id, session_id: other.session_id, tmux_session: 'task-6e8f4b01' } })
    })
    expect(button(stopped)).toBeDisabled()
    expect(button(other)).toBeEnabled()

    await act(async () => {
      finishers.get(stopped.id)!({ ok: true, launched: { id: stopped.id, session_id: STOPPED_SID, tmux_session: 'task-5d7e3a90' } })
    })
    expect(button(stopped)).toBeEnabled()
    expect(resume).toHaveBeenCalledTimes(2)
  })

  it('shows why a resume was refused', async () => {
    const resume = vi.fn().mockResolvedValue({ ok: false, error: "a tmux session with the task's name already exists on the host" })
    renderDashboard(tasksState({ data: base, resume }))

    await act(async () => {
      fireEvent.click(within(screen.getByTestId(`task-card-${stopped.id}`)).getByRole('button', { name: /^Resume/ }))
    })

    expect(screen.getByRole('alert').textContent).toBe(
      "Could not resume old: a tmux session with the task's name already exists on the host",
    )
    expect(within(screen.getByTestId(`task-card-${stopped.id}`)).getByRole('button', { name: /^Resume/ })).toBeEnabled()
  })

  // efficacy:exempt unchanged by this branch; the new describe block after it falls inside its line range
  it('closes the New task dialog on Cancel without starting anything', () => {
    const launch = vi.fn()
    renderDashboard(tasksState({ data: base, launch }))
    fireEvent.click(screen.getByRole('button', { name: 'New task' }))
    fireEvent.click(within(screen.getByRole('dialog', { name: 'New task' })).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(launch).not.toHaveBeenCalled()
  })
})

describe('TaskDashboard summaries', () => {
  const summarized: TasksResponse = {
    hosts: [{ name: '', status: 'ok', collected_at: '2026-09-25T12:00:00Z' }],
    summaries_enabled: true,
    tasks: [
      task({
        id: 'idle-s', state: 'idle', cwd: '/workspace/user/panemux',
        summary: {
          state: 'ready', text: 'Adding task summaries to the dashboard.',
          remaining: ['Update the docs', 'Run make check', 'Open a PR'], summarized_at: '2026-09-25T11:59:00Z',
        },
      }),
      task({
        id: 'wait-s', state: 'wait', waiting_for: 'permission', cwd: '/workspace/user/api',
        summary: { state: 'ready', text: 'Migrating the API.', remaining: ['Approve the migration'] },
      }),
      task({
        id: 'stop-done', state: 'stop', cwd: '/workspace/user/service-b', location: { kind: 'none', attachable: false },
        summary: { state: 'ready', text: 'service-b was released.', remaining: [], done_candidate: true },
      }),
      task({ id: 'stop-new', state: 'stop', session_id: 'bbbbbbbb-0000', cwd: '/workspace/user/old', location: { kind: 'none', attachable: false } }),
      task({ id: 'busy-old', state: 'busy', session_id: 'cccccccc-0000', cwd: '/workspace/user/busy', summary: { state: 'ready', text: 'Earlier work.', remaining: ['x'], outdated: true } }),
      task({ id: 'failed', state: 'idle', session_id: 'dddddddd-0000', cwd: '/workspace/user/failed', summary: { state: 'error', error: 'claude exited with status 1' } }),
      task({ id: 'unreadable', state: 'idle', session_id: 'eeeeeeee-0000', cwd: '/workspace/user/unreadable', summary: { state: 'unreadable' } }),
      task({ id: 'pending', state: 'idle', session_id: 'ffffffff-0000', cwd: '/workspace/user/pending', summary: { state: 'pending' } }),
    ],
  }

  function selectCard(id: string) {
    fireEvent.click(within(screen.getByTestId(`task-card-${id}`)).getByRole('button', { pressed: false }))
  }

  function workSection() {
    return within(screen.getByRole('complementary', { name: 'Task details' })).getByRole('region', { name: 'Work' })
  }

  it('filters by the summary text and the session name, again when a summary arrives or is being redone', () => {
    const view = (data: TasksResponse) => (
      <TaskDashboard tasksState={tasksState({ data })} workspaces={workspaces} onOpenTask={vi.fn()} onShowWorkspaces={vi.fn()} now={() => NOW} />
    )
    const { rerender } = render(view(summarized))
    const cards = () => screen.queryAllByTestId(/^task-card-/).map((el) => el.dataset.testid)
    const search = screen.getByRole('searchbox', { name: 'Filter tasks' })

    fireEvent.change(search, { target: { value: 'migrating THE api' } })
    expect(cards()).toEqual(['task-card-wait-s'])

    // The summary of a task still being worked on is redone: the text shown
    // while it is pending stays searchable.
    const redoing = (text: string): TasksResponse => ({
      ...summarized,
      tasks: summarized.tasks.map((t) =>
        t.id === 'pending' ? { ...t, summary: { state: 'pending', text, outdated: true } } : t,
      ),
    })
    fireEvent.change(search, { target: { value: '請求' } })
    expect(cards()).toEqual([])
    rerender(view(redoing('請求書の再送を実装中。')))
    expect(cards()).toEqual(['task-card-pending'])
    rerender(view(redoing('Something else now.')))
    expect(cards()).toEqual([])

    fireEvent.change(search, { target: { value: 'night-shift' } })
    expect(cards()).toEqual([])
    rerender(view({
      ...summarized,
      tasks: summarized.tasks.map((t) =>
        t.id === 'failed' ? { ...t, location: { kind: 'tmux', tmux_session: 'night-shift', attachable: true } } : t,
      ),
    }))
    expect(cards()).toEqual(['task-card-failed'])
  })

  it('shows the summary and what comes next on a card, and the reason on a waiting one', () => {
    renderDashboard(tasksState({ data: summarized }))
    const idle = screen.getByTestId('task-card-idle-s')
    expect(idle).toHaveTextContent('Adding task summaries to the dashboard.')
    expect(within(idle).getByTestId('task-next')).toHaveTextContent('Next: Update the docs · 3 left')

    const waiting = screen.getByTestId('task-card-wait-s')
    expect(waiting).toHaveTextContent('permission · open the pane to respond')
    expect(waiting).not.toHaveTextContent('Migrating the API.')
    expect(within(waiting).getByTestId('task-next')).toHaveTextContent('Next: Approve the migration · 1 left')
  })

  it('marks a task the summary found finished as a done candidate until a person marks it done', () => {
    renderDashboard(tasksState({ data: summarized }))
    expect(within(screen.getByTestId('task-card-stop-done')).getByText('Done?')).toBeInTheDocument()
    expect(within(screen.getByTestId('task-card-idle-s')).queryByText('Done?')).toBeNull()

    selectCard('stop-done')
    const detail = screen.getByRole('complementary', { name: 'Task details' })
    expect(detail).toHaveTextContent('The summary finds no work left: a candidate for Mark done.')
    expect(within(workSection()).getByText('No remaining work found.')).toBeInTheDocument()
  })

  it('says when a model other than the requested lightweight model made the summary, and says nothing when that model did', () => {
    const data = {
      ...summarized,
      tasks: summarized.tasks.map((t) => (t.id === 'idle-s' && t.summary
        ? { ...t, summary: { ...t.summary, unexpected_model: 'claude-opus-5-5' } }
        : t)),
    }
    renderDashboard(tasksState({ data }))
    selectCard('idle-s')
    expect(within(workSection()).getByTestId('task-summary-model')).toHaveTextContent(
      'Summarized by claude-opus-5-5, not the lightweight model requested for summaries.',
    )
    selectCard('wait-s')
    expect(within(workSection()).queryByTestId('task-summary-model')).toBeNull()
  })

  it('does not call a task marked done a candidate', () => {
    const data = { ...summarized, tasks: summarized.tasks.map((t) => (t.id === 'stop-done' ? { ...t, done: true } : t)) }
    renderDashboard(tasksState({ data }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'Show done' }))
    const card = screen.getByTestId('task-card-stop-done')
    expect(card).toHaveTextContent('service-b was released.')
    expect(within(card).queryByText('Done?')).toBeNull()
  })

  it('shows the work and what remains in the detail panel', () => {
    renderDashboard(tasksState({ data: summarized }))
    selectCard('idle-s')
    const work = workSection()
    expect(work).toHaveTextContent('Adding task summaries to the dashboard.')
    expect(within(work).getAllByRole('listitem').map((item) => item.textContent)).toEqual([
      'Update the docs', 'Run make check', 'Open a PR',
    ])
    expect(within(work).queryByRole('button', { name: /Summarize/ })).toBeNull()
  })

  it('says when a summary is outdated, pending, failed or unreadable', () => {
    renderDashboard(tasksState({ data: summarized }))
    selectCard('busy-old')
    expect(workSection()).toHaveTextContent('Earlier work.')
    expect(workSection()).toHaveTextContent('The conversation has changed since this summary.')
    expect(within(workSection()).getByRole('button', { name: 'Summarize again' })).toBeInTheDocument()

    selectCard('pending')
    expect(workSection()).toHaveTextContent('Summarizing…')
    expect(within(workSection()).queryByRole('button', { name: /Summarize/ })).toBeNull()

    selectCard('failed')
    expect(workSection()).toHaveTextContent('Could not summarize: claude exited with status 1')

    selectCard('unreadable')
    expect(workSection()).toHaveTextContent('has no messages the dashboard can read')
  })

  it('offers a summary again once a log it could not read has changed', async () => {
    const requestSummary = vi.fn().mockResolvedValue(null)
    const data = {
      ...summarized,
      tasks: summarized.tasks.map((t) => (t.id === 'unreadable' ? { ...t, summary: { state: 'unreadable' as const, outdated: true } } : t)),
    }
    renderDashboard(tasksState({ data, requestSummary }))
    selectCard('unreadable')
    expect(workSection()).toHaveTextContent('The conversation has changed since it could not be read.')
    const button = within(workSection()).getByRole('button', { name: 'Summarize' })
    expect(button).toBeEnabled()
    await act(async () => {
      fireEvent.click(button)
    })
    expect(requestSummary).toHaveBeenCalledWith(expect.objectContaining({ id: 'unreadable' }))
  })

  it('offers no summary of a log it cannot read, and says why', () => {
    const requestSummary = vi.fn()
    renderDashboard(tasksState({ data: summarized, requestSummary }))
    selectCard('unreadable')
    const button = within(workSection()).getByRole('button', { name: 'Summarize' })
    expect(button).toBeDisabled()
    expect(button).toHaveAttribute('title', 'The conversation log cannot be read, so it cannot be summarized.')
    fireEvent.click(button)
    expect(requestSummary).not.toHaveBeenCalled()
  })

  it('asks for the summary of a stopped task when it is selected, and not of a running one', () => {
    const requestSummary = vi.fn().mockResolvedValue(null)
    renderDashboard(tasksState({ data: summarized, requestSummary }))

    selectCard('stop-new')
    expect(requestSummary).toHaveBeenCalledTimes(1)
    expect(requestSummary).toHaveBeenCalledWith(expect.objectContaining({ id: 'stop-new' }))

    selectCard('idle-s')
    selectCard('busy-old')
    selectCard('stop-done')
    expect(requestSummary).toHaveBeenCalledTimes(1)
  })

  it('retries a failed summary with the Summarize button, and shows why a request failed', async () => {
    const requestSummary = vi.fn().mockResolvedValue('task summaries are disabled (task_dashboard.summary.enabled)')
    renderDashboard(tasksState({ data: summarized, requestSummary }))
    selectCard('failed')

    await act(async () => {
      fireEvent.click(within(workSection()).getByRole('button', { name: 'Summarize again' }))
    })
    expect(requestSummary).toHaveBeenCalledWith(expect.objectContaining({ id: 'failed' }))
    expect(within(workSection()).getByRole('alert')).toHaveTextContent(
      'Could not ask for a summary: task summaries are disabled (task_dashboard.summary.enabled)',
    )
  })

  it('says summaries are off, and asks for nothing, when they are not enabled', () => {
    const requestSummary = vi.fn()
    renderDashboard(tasksState({ data: { ...summarized, summaries_enabled: false }, requestSummary }))
    selectCard('stop-new')
    expect(workSection()).toHaveTextContent('Summaries are off. Set task_dashboard.summary.enabled')
    expect(requestSummary).not.toHaveBeenCalled()
  })

  it('disables Summarize with the reason where the task cannot be summarized yet', () => {
    renderDashboard(tasksState({ data: { ...response, summaries_enabled: true } }))
    selectCard('run-1')
    expect(workSection()).toHaveTextContent('Summarize is not available: the task has no session ID yet.')
    expect(within(workSection()).getByRole('button', { name: 'Summarize' })).toBeDisabled()
  })

  it('says a task whose agent does not summarize has no summary, and offers no Summarize', () => {
    const data = {
      ...response, summaries_enabled: true,
      tasks: [task({ id: 'cursor-1', agent: 'cursor', state: 'stop', location: { kind: 'none', attachable: false }, actions: {} })],
    }
    const requestSummary = vi.fn()
    renderDashboard(tasksState({ data, requestSummary }))
    selectCard('cursor-1')
    expect(workSection()).toHaveTextContent('cursor does not summarize its tasks.')
    expect(within(workSection()).queryByRole('button', { name: /Summarize/ })).toBeNull()
    expect(requestSummary).not.toHaveBeenCalled()
  })

  // efficacy:exempt unchanged by this branch; the tests appended after it fall inside its line range
  it('says a working task is summarized once it stops working', () => {
    const data = { ...summarized, tasks: [task({ id: 'busy-new', state: 'busy', session_id: 'abababab-0000' })] }
    renderDashboard(tasksState({ data }))
    selectCard('busy-new')
    expect(workSection()).toHaveTextContent('Summarized when it stops working.')
    expect(within(workSection()).getByRole('button', { name: 'Summarize' })).toBeInTheDocument()
  })
})
describe('TaskDashboard focus request (issue #279)', () => {
  function renderWithFocus(focusRequest: { taskId: string; seq: number } | null, state = tasksState()) {
    const onFocusRequestHandled = vi.fn()
    const view = render(
      <TaskDashboard
        tasksState={state}
        workspaces={workspaces}
        onOpenTask={vi.fn()}
        onShowWorkspaces={vi.fn()}
        now={() => NOW}
        focusRequest={focusRequest}
        onFocusRequestHandled={onFocusRequestHandled}
      />,
    )
    return { ...view, onFocusRequestHandled }
  }

  it('selects and highlights the requested task, and says it handled the request', () => {
    const { onFocusRequestHandled } = renderWithFocus({ taskId: 'wait-1', seq: 1 })
    const card = screen.getByTestId('task-card-wait-1')
    expect(card).toHaveAttribute('data-selected', 'true')
    expect(card).toHaveClass('td-card-flash')
    expect(onFocusRequestHandled).toHaveBeenCalledTimes(1)
  })

  it('clears the filters that would hide the requested task', () => {
    const { rerender } = renderWithFocus(null)
    fireEvent.change(screen.getByRole('searchbox', { name: 'Filter tasks' }), { target: { value: 'payment' } })
    fireEvent.change(screen.getByRole('combobox', { name: 'Show host' }), { target: { value: 'dev-server' } })
    expect(screen.queryByTestId('task-card-wait-1')).toBeNull()

    rerender(
      <TaskDashboard
        tasksState={tasksState()}
        workspaces={workspaces}
        onOpenTask={vi.fn()}
        onShowWorkspaces={vi.fn()}
        now={() => NOW}
        focusRequest={{ taskId: 'wait-1', seq: 1 }}
        onFocusRequestHandled={vi.fn()}
      />,
    )
    expect(screen.getByTestId('task-card-wait-1')).toHaveAttribute('data-selected', 'true')
    expect(screen.getByRole('searchbox', { name: 'Filter tasks' })).toHaveValue('')
  })

  it('reaches a waiting task recorded as done, which stays in its state column', () => {
    const doneState = tasksState({
      data: { ...response, tasks: [...response.tasks, task({ id: 'wait-done', state: 'wait', done: true })] },
    })
    renderWithFocus({ taskId: 'wait-done', seq: 1 }, doneState)
    expect(screen.getByRole('checkbox', { name: 'Show done' })).not.toBeChecked()
    expect(screen.getByTestId('task-card-wait-done')).toHaveAttribute('data-selected', 'true')
  })

  it('waits for the requested task to arrive with a later collection', () => {
    const empty = tasksState({ data: { ...response, tasks: [] } })
    const { rerender, onFocusRequestHandled } = renderWithFocus({ taskId: 'wait-1', seq: 1 }, empty)
    expect(onFocusRequestHandled).not.toHaveBeenCalled()

    rerender(
      <TaskDashboard
        tasksState={tasksState()}
        workspaces={workspaces}
        onOpenTask={vi.fn()}
        onShowWorkspaces={vi.fn()}
        now={() => NOW}
        focusRequest={{ taskId: 'wait-1', seq: 1 }}
        onFocusRequestHandled={onFocusRequestHandled}
      />,
    )
    expect(screen.getByTestId('task-card-wait-1')).toHaveAttribute('data-selected', 'true')
    expect(onFocusRequestHandled).toHaveBeenCalledTimes(1)
  })
})

describe('TaskDashboard listed tasks (issue #279)', () => {
  // efficacy:exempt unchanged by this branch — the red-check maps the blank line before the describe
  // block appended below this one onto this test.
  it('reports the tasks it lists after its filters, for deciding whether a wait is visible', () => {
    const onListedTasksChange = vi.fn()
    render(
      <TaskDashboard
        tasksState={tasksState()}
        workspaces={workspaces}
        onOpenTask={vi.fn()}
        onShowWorkspaces={vi.fn()}
        now={() => NOW}
        onListedTasksChange={onListedTasksChange}
      />,
    )
    const listed = onListedTasksChange.mock.lastCall?.[0] as ReadonlySet<string>
    expect(listed.has('wait-1')).toBe(true)

    // A filter hides the cards, but the Attention queue still shows the wait.
    fireEvent.change(screen.getByRole('searchbox', { name: 'Filter tasks' }), { target: { value: 'no task matches this' } })
    expect([...(onListedTasksChange.mock.lastCall?.[0] as ReadonlySet<string>)]).toEqual(['wait-1'])
  })
})

describe('TaskDashboard unreadable session state (issue #313)', () => {
  const unreadableHosts: TasksState['data'] = {
    hosts: [
      {
        name: '',
        status: 'ok',
        unreadable_state_files: [
          { file: '5.json', reason: 'not_json', detail: 'unexpected end of JSON input', pid: 5, location: { kind: 'outside', attachable: false } },
          { file: 'odd.json', reason: 'invalid_pid' },
        ],
      },
      { name: 'gpu-1', status: 'ok', unreadable_state_files: [{ file: '9.json', reason: 'invalid_session_id' }] },
      { name: 'build-box', status: 'ok' },
    ],
    tasks: [],
  }

  // efficacy:exempt the absence the reverted implementation also has: it guards the warning's
  // condition, which the tests below make go red.
  it('shows no warning while every state file can be read', () => {
    renderDashboard()
    expect(screen.queryByRole('button', { name: /unreadable/ })).not.toBeInTheDocument()
  })

  it('shows one warning with the count across every host, among the actions rather than the hosts', () => {
    renderDashboard(tasksState({ data: unreadableHosts }))
    const warning = screen.getByRole('button', { name: '3 unreadable session state files — show details' })
    expect(warning).toHaveTextContent('3 unreadable')
    expect(warning).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByRole('list', { name: 'Hosts' })).not.toContainElement(warning)
    const actions = warning.closest('.td-top-actions')
    expect(actions).not.toBeNull()
    expect(actions?.firstElementChild).toBe(warning)
    expect(actions).toContainElement(screen.getByRole('button', { name: 'Refresh' }))
  })

  it('opens and closes the details', () => {
    renderDashboard(tasksState({ data: unreadableHosts }))
    fireEvent.click(screen.getByRole('button', { name: /show details/ }))
    const dialog = screen.getByRole('dialog', { name: 'Unreadable session state · 3 files on 2 hosts' })
    expect(within(dialog).getAllByRole('row')).toHaveLength(4)
    expect(screen.getByRole('button', { name: /unreadable session state files/, hidden: true })).toHaveAttribute(
      'aria-expanded',
      'true',
    )
    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('stays closed when the files are gone and come back', () => {
    const dashboard = (state: TasksState) => (
      <TaskDashboard
        tasksState={state}
        workspaces={workspaces}
        onOpenTask={vi.fn()}
        onShowWorkspaces={vi.fn()}
        now={() => NOW}
      />
    )
    const { rerender } = render(dashboard(tasksState({ data: unreadableHosts })))
    fireEvent.click(screen.getByRole('button', { name: /show details/ }))
    expect(screen.getByRole('dialog', { name: /Unreadable/ })).toBeInTheDocument()
    rerender(dashboard(tasksState({ data: { hosts: [{ name: '', status: 'ok' }], tasks: [] } })))
    expect(screen.queryByRole('dialog', { name: /Unreadable/ })).not.toBeInTheDocument()
    rerender(dashboard(tasksState({ data: unreadableHosts })))
    expect(screen.queryByRole('dialog', { name: /Unreadable/ })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: /show details/ })).toHaveAttribute('aria-expanded', 'false')
  })

  //efficacy:exempt unchanged by #384: the Input given describe block after it falls inside its line range
  it('says file, not files, for one', () => {
    renderDashboard(
      tasksState({
        data: { hosts: [{ name: '', status: 'ok', unreadable_state_files: [{ file: 'a.json', reason: 'not_json' }] }], tasks: [] },
      }),
    )
    expect(screen.getByRole('button', { name: '1 unreadable session state file — show details' })).toBeInTheDocument()
  })
})

describe('TaskDashboard Input given', () => {
  const detail = () => screen.getByRole('complementary', { name: 'Task details' })
  const approval = task({
    id: 'approval', agent: 'codex', state: 'wait', waiting_for: 'a permission request from codex', wait_signature: 'w1-abc',
  })
  const question = task({
    id: 'question', agent: 'codex', state: 'wait', waiting_for: 'a question from codex', wait_signature: 'w1-def',
  })
  const data = { ...response, tasks: [approval, question] }

  it('marks a codex permission request answered', async () => {
    const inputGiven = vi.fn().mockResolvedValue(null)
    renderDashboard(tasksState({ data, inputGiven }))
    fireEvent.click(screen.getByTestId('task-card-approval'))

    await act(async () => {
      fireEvent.click(within(detail()).getByRole('button', { name: 'Input given' }))
    })
    expect(inputGiven).toHaveBeenCalledWith(expect.objectContaining({ id: 'approval' }))
  })

  it('sends one Input given for a wait however many of its buttons are pressed', async () => {
    let answer: ((failure: string | null) => void) | undefined
    const inputGiven = vi.fn(() => new Promise<string | null>((resolve) => { answer = resolve }))
    renderDashboard(tasksState({ data, inputGiven }))
    fireEvent.click(screen.getByTestId('task-card-approval'))

    fireEvent.click(screen.getByRole('button', { name: /^Input given: / }))
    const second = within(detail()).getByRole('button', { name: 'Input given' })
    fireEvent.click(second)
    expect(inputGiven).toHaveBeenCalledTimes(1)
    // The second press waits on the first request: still pending, and given
    // that request's failure.
    expect(second).toBeDisabled()
    await act(async () => { answer?.('host refused') })
    expect(detail()).toHaveTextContent('Could not mark the input given: host refused')
    expect(within(screen.getByRole('region', { name: 'Attention' })).getByRole('alert')).toHaveTextContent('host refused')
  })

  it('shows why Input given failed', async () => {
    renderDashboard(tasksState({ data, inputGiven: vi.fn().mockResolvedValue('no wait signature') }))
    fireEvent.click(screen.getByTestId('task-card-approval'))

    await act(async () => {
      fireEvent.click(within(detail()).getByRole('button', { name: 'Input given' }))
    })
    expect(detail()).toHaveTextContent('Could not mark the input given: no wait signature')
  })

  it('offers Input given only for a permission request', () => {
    renderDashboard(tasksState({ data }))
    fireEvent.click(screen.getByTestId('task-card-approval'))
    expect(within(detail()).getByRole('button', { name: 'Input given' })).toBeInTheDocument()
    fireEvent.click(screen.getByTestId('task-card-question'))
    expect(within(detail()).queryByRole('button', { name: 'Input given' })).toBeNull()
  })
})


it('switches only the list, sorts columns, and preserves selection and card order', () => {
  renderDashboard()
  fireEvent.click(within(screen.getByTestId('task-card-busy-1')).getByRole('button', { name: 'payment' }))
  const detail = screen.getByRole('complementary', { name: 'Task details' })
  fireEvent.click(screen.getByRole('button', { name: 'Table' }))
  expect(rows()).toEqual(['wait-1', 'busy-1', 'idle-1', 'run-1', 'stop-1'])
  expect(screen.getByRole('columnheader', { name: /State/ })).toHaveAttribute('aria-sort', 'ascending')
  fireEvent.click(within(table()).getByRole('button', { name: /Sort by State/ }))
  expect(rows()).toEqual(['stop-1', 'run-1', 'idle-1', 'busy-1', 'wait-1'])
  expect(screen.getByRole('columnheader', { name: /State/ })).toHaveAttribute('aria-sort', 'descending')
  fireEvent.click(within(table()).getByRole('button', { name: /Sort by Elapsed/ }))
  expect(screen.getByRole('columnheader', { name: /Elapsed/ })).toHaveAttribute('aria-sort', 'descending')
  expect(table().querySelectorAll('[aria-sort]')).toHaveLength(1)
  expect(screen.getByRole('complementary', { name: 'Task details' })).toBe(detail)
  expect(within(screen.getByTestId('task-row-busy-1')).getByRole('button', { name: 'payment' })).toHaveAttribute('aria-pressed', 'true')
  fireEvent.click(screen.getByRole('button', { name: 'Cards' }))
  expect(screen.getByTestId('task-card-busy-1')).toHaveAttribute('data-selected', 'true')
})

it('uses common actions without selecting the row and exposes independent columns', () => {
  const { onOpenTask } = renderDashboard()
  fireEvent.click(screen.getByRole('button', { name: 'Table' }))
  const row = screen.getByTestId('task-row-busy-1')
  expect(within(table()).getAllByRole('columnheader')).toHaveLength(9)
  expect(row).toHaveTextContent('Claude Code')
  expect(row).toHaveTextContent('PAY-418-retry')
  fireEvent.click(within(row).getByRole('link', { name: 'PR #87' }))
  expect(row).toHaveAttribute('data-selected', 'false')
  fireEvent.click(within(row).getByRole('button', { name: /^Go to pane/ }))
  expect(onOpenTask).toHaveBeenCalledTimes(1)
  expect(row).toHaveAttribute('data-selected', 'false')
  expect(within(screen.getByTestId('task-row-stop-1')).getByRole('button', { name: /^Resume/ })).toBeDisabled()
  expect(within(screen.getByTestId('task-row-idle-1')).queryByRole('button', { name: /^Open/ })).not.toBeInTheDocument()
})

it('shares filters, label duplicates, done visibility, and empty results', () => {
  const tasks = [task({ id: 'a', labels: ['red', 'blue'] }), task({ id: 'done', state: 'stop', done: true })]
  const onListedTasksChange = vi.fn()
  render(<TaskDashboard tasksState={tasksState({ data: { ...response, tasks } })} workspaces={[]} onOpenTask={vi.fn()} onShowWorkspaces={vi.fn()} onListedTasksChange={onListedTasksChange} />)
  fireEvent.click(screen.getByRole('button', { name: 'Table' }))
  fireEvent.change(screen.getByLabelText('Group tasks by'), { target: { value: 'label' } })
  expect(rows()).toEqual(['a', 'a'])
  expect(onListedTasksChange).toHaveBeenLastCalledWith(new Set(['a']))
  fireEvent.click(screen.getByLabelText('Show done'))
  expect(rows()).toEqual(['a', 'a', 'done'])
  fireEvent.change(screen.getByLabelText('Filter tasks'), { target: { value: 'no-match' } })
  expect(within(table()).getByText('No matching sessions')).toBeInTheDocument()
})

it('retains separate list scroll positions and focuses notification targets in the table', () => {
  const state = tasksState()
  const props = { tasksState: state, workspaces, onOpenTask: vi.fn(), onShowWorkspaces: vi.fn() }
  const view = render(<TaskDashboard {...props} />)
  const board = screen.getByRole('region', { name: 'Task board' })
  board.scrollTop = 90
  board.scrollLeft = 120
  fireEvent.scroll(board)
  fireEvent.click(screen.getByRole('button', { name: 'Table' }))
  const list = screen.getByRole('region', { name: 'Task table' })
  expect(list.scrollLeft).toBe(0)
  list.scrollTop = 40
  list.scrollLeft = 230
  fireEvent.scroll(list)
  fireEvent.click(screen.getByRole('button', { name: 'Cards' }))
  expect(screen.getByRole('region', { name: 'Task board' }).scrollLeft).toBe(120)
  fireEvent.click(screen.getByRole('button', { name: 'Table' }))
  expect(screen.getByRole('region', { name: 'Task table' }).scrollLeft).toBe(230)
  view.rerender(<TaskDashboard {...props} focusRequest={{ taskId: 'busy-1', seq: 1 }} />)
  expect(within(screen.getByTestId('task-row-busy-1')).getByRole('button', { name: 'payment' })).toHaveFocus()
})


it.each(['Session', 'State', 'Elapsed', 'Host', 'Agent', 'Repository', 'Branch'])('toggles the %s table heading using a native button', (title) => {
  renderDashboard()
  fireEvent.click(screen.getByRole('button', { name: 'Table' }))
  const heading = screen.getByRole('columnheader', { name: new RegExp(title) })
  const button = within(heading).getByRole('button')
  fireEvent.click(button)
  const first = heading.getAttribute('aria-sort')
  fireEvent.click(button)
  expect(heading).toHaveAttribute('aria-sort', first === 'ascending' ? 'descending' : 'ascending')
  expect(screen.getByRole('table').querySelectorAll('[aria-sort]')).toHaveLength(1)
})

it('preserves task focus, selection, and sorting when a collection changes state', () => {
  const state = tasksState()
  const props = { tasksState: state, workspaces, onOpenTask: vi.fn(), onShowWorkspaces: vi.fn() }
  const rendered = render(<TaskDashboard {...props} />)
  fireEvent.click(screen.getByRole('button', { name: 'Table' }))
  const button = within(screen.getByTestId('task-row-busy-1')).getByRole('button', { name: 'payment' })
  fireEvent.click(button)
  button.focus()
  rendered.rerender(<TaskDashboard {...props} tasksState={{ ...state, data: { ...response, tasks: response.tasks.map(t => t.id === 'busy-1' ? { ...t, state: 'wait' } : t) } }} />)
  expect(button).toHaveFocus()
  expect(button).toHaveAttribute('aria-pressed', 'true')
  expect(within(screen.getByRole('table')).getAllByTestId(/^task-row-/)[0]).toHaveAttribute('data-task-id', 'busy-1')
})


it('updates elapsed display without recomputing table order on clock ticks', () => {
  vi.useFakeTimers()
  try {
    const clock = vi.fn(() => NOW)
    render(<TaskDashboard tasksState={tasksState()} workspaces={[]} onOpenTask={vi.fn()} onShowWorkspaces={vi.fn()} now={clock} />)
    fireEvent.click(screen.getByRole('button', { name: 'Table' }))
    fireEvent.click(screen.getByRole('button', { name: /Sort by Elapsed/ }))
    clock.mockClear()
    act(() => { vi.advanceTimersByTime(5000) })
    expect(clock).toHaveBeenCalledTimes(1)
  } finally {
    vi.useRealTimers()
  }
})


it('uses singular and plural session counts in table groups', () => {
  renderDashboard()
  fireEvent.click(screen.getByRole('button', { name: 'Table' }))
  fireEvent.change(screen.getByLabelText('Group tasks by'), { target: { value: 'host' } })
  expect(screen.getByRole('rowheader', { name: 'Local · 4 sessions' })).toBeInTheDocument()
  expect(screen.getByRole('rowheader', { name: 'dev-server · 1 session' })).toBeInTheDocument()
})

it.each(['Cards', 'Table'])('keeps the view toggle focused when leaving %s during a notification flash', (mode) => {
  vi.useFakeTimers()
  try {
    const props = { tasksState: tasksState(), workspaces, onOpenTask: vi.fn(), onShowWorkspaces: vi.fn() }
    const rendered = render(<TaskDashboard {...props} />)
    fireEvent.click(screen.getByRole('button', { name: mode }))
    rendered.rerender(<TaskDashboard {...props} focusRequest={{ taskId: 'busy-1', seq: 1 }} />)
    const target = screen.getByTestId(`${mode === 'Cards' ? 'task-card' : 'task-row'}-busy-1`)
    expect(within(target).getByRole('button', { name: 'payment' })).toHaveFocus()
    act(() => { vi.advanceTimersByTime(1000) })
    const toggle = screen.getByRole('button', { name: mode === 'Cards' ? 'Table' : 'Cards' })
    toggle.focus()
    fireEvent.click(toggle)
    expect(toggle).toHaveFocus()
    act(() => { vi.advanceTimersByTime(800) })
    expect(screen.getByTestId('task-card-busy-1')).not.toHaveClass('td-card-flash')
    expect(screen.getByTestId('task-row-busy-1')).not.toHaveClass('td-card-flash')
    // A second explicit jump to the same task is still a new focus request.
    rendered.rerender(<TaskDashboard {...props} focusRequest={{ taskId: 'busy-1', seq: 2 }} />)
    const nextTarget = screen.getByTestId(`${mode === 'Cards' ? 'task-row' : 'task-card'}-busy-1`)
    expect(within(nextTarget).getByRole('button', { name: 'payment' })).toHaveFocus()
  } finally {
    vi.useRealTimers()
  }
})


it.each(['host', 'label', 'repo'])('renders %s as named groups containing every state, with group counts', mode => {
  const data = { ...response, tasks: [
    task({ id: 'a', state: 'busy', labels: ['alpha', 'beta'], git: { repo: 'alpha' } }),
    task({ id: 'b', host: 'build-box', state: 'wait', labels: ['beta'], git: { repo: 'beta' } }),
  ] }
  const listed = vi.fn()
  render(<TaskDashboard tasksState={tasksState({ data })} workspaces={[]} onOpenTask={vi.fn()} onShowWorkspaces={vi.fn()} onListedTasksChange={listed} />)
  fireEvent.change(screen.getByLabelText('Group tasks by'), { target: { value: mode } })
  const board = screen.getByRole('region', { name: 'Task board' })
  const title = mode === 'host' ? 'Local' : 'alpha'
  const group = within(board).getByRole('region', { name: `${title} · 1 task` })
  expect(within(group).getAllByRole('heading', { level: 2 })).toHaveLength(1)
  expect(within(group).getAllByRole('heading', { level: 3 })).toHaveLength(5)
  expect(within(group).getByRole('heading', { level: 3, name: /Working/ })).toHaveTextContent('Working1')
  expect(within(group).getByRole('heading', { level: 3, name: /Stopped/ })).toHaveTextContent('Stopped0')
  expect(within(group).getByRole('region', { name: `${title} — Working` })).toHaveTextContent('panemux')
  expect(within(group).getByRole('region', { name: `${title} — Stopped` })).toHaveTextContent('None')
  expect(listed).toHaveBeenLastCalledWith(new Set(['a', 'b']))
  fireEvent.click(within(group).getByRole('button', { name: 'panemux' }))
  expect(screen.getByRole('complementary', { name: 'Task details' })).toBeInTheDocument()
  if (mode === 'label') {
    const copies = within(board).getAllByTestId('task-card-a')
    expect(copies).toHaveLength(2)
    copies.forEach(copy => expect(copy).toHaveAttribute('data-selected', 'true'))
  }
  fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'no-such-task' } })
  expect(within(board).getByText('No tasks')).toBeInTheDocument()
  expect(within(board).queryByRole('heading')).toBeNull()
})

it('keeps selected task details as a poll moves it across host and state groups', () => {
  const state = tasksState()
  const props = { tasksState: state, workspaces, onOpenTask: vi.fn(), onShowWorkspaces: vi.fn() }
  const view = render(<TaskDashboard {...props} />)
  fireEvent.change(screen.getByLabelText('Group tasks by'), { target: { value: 'host' } })
  fireEvent.click(within(screen.getByTestId('task-card-busy-1')).getByRole('button', { name: 'payment' }))
  view.rerender(<TaskDashboard {...props} tasksState={{ ...state, data: { ...response, tasks: response.tasks.map(t => t.id === 'busy-1' ? { ...t, host: '', state: 'wait' } : t) } }} />)
  const moved = within(screen.getByRole('region', { name: 'Local — Waiting for input' })).getByTestId('task-card-busy-1')
  expect(moved).toHaveAttribute('data-selected', 'true')
  expect(screen.getByRole('complementary', { name: 'Task details' })).toHaveTextContent('payment')
})

it('keeps Local and the SSH connection Local separate in the table too', () => {
  renderDashboard(tasksState({ data: { ...response, tasks: [task({ id: 'here' }), task({ id: 'ssh', host: 'Local' })] } }))
  fireEvent.change(screen.getByLabelText('Group tasks by'), { target: { value: 'host' } })
  fireEvent.click(screen.getByRole('button', { name: 'Table' }))
  expect(screen.getByRole('rowheader', { name: 'Local · 1 session' })).toBeInTheDocument()
  expect(screen.getByRole('rowheader', { name: 'Local (SSH) · 1 session' })).toBeInTheDocument()
})

// The table and the cards write each state with the shared glyph and label,
// not only a Kanban column's title or a border color.
it('writes each state in the table and on each card with the shared vocabulary', () => {
  renderDashboard()
  const card = (id: string) => within(screen.getByTestId(`task-card-${id}`)).getByText(/^[◆●○◎?■] /)
  expect(card('run-1')).toHaveTextContent('◎ Running')
  expect(card('stop-1')).toHaveTextContent('■ Stopped')
  fireEvent.click(screen.getByRole('button', { name: 'Table' }))
  const state = (id: string) => within(screen.getByTestId(`task-row-${id}`)).getByText(/^[◆●○◎?■] /)
  expect(state('wait-1')).toHaveTextContent('◆ Waiting for input')
  expect(state('busy-1')).toHaveTextContent('● Working')
  expect(state('idle-1')).toHaveTextContent('○ Idle')
  expect(state('run-1')).toHaveTextContent('◎ Running')
  expect(state('stop-1')).toHaveTextContent('■ Stopped')
})

// Without the event stream the list is read only on a slow timer, so it
// does not claim to be live.
it.each([
  ['connecting', 'connecting'],
  ['offline', 'reconnecting'],
] as const)('says %s stream is %s rather than live', (stream, label) => {
  render(
    <TaskDashboard
      tasksState={tasksState()}
      workspaces={workspaces}
      onOpenTask={vi.fn()}
      onShowWorkspaces={vi.fn()}
      now={() => NOW}
      stream={stream}
    />,
  )
  expect(screen.getByText(new RegExp(`Updated just now · ${label}`))).toBeInTheDocument()
})
