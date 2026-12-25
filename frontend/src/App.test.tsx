import { useContext } from 'react'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { App } from './App'
import { LayoutActionsContext } from './components/SplitContainer'
import type { LayoutNode, WorkspacesResponse } from './schemas'
import { applyTaskEventFrame, type TaskEventStore } from './utils/taskEvents'

const mockTerminalPane = vi.hoisted(() => vi.fn(({ pane }: { pane: { id: string } }) => <div data-pane-id={pane.id} />))

vi.mock('./components/TerminalPane', () => ({
  TerminalPane: mockTerminalPane,
}))

const devLayout: LayoutNode = {
  direction: 'horizontal',
  children: [
    { size: 50, pane: { id: 'main', type: 'local' } },
    { size: 50, pane: { id: 'side', type: 'local' } },
  ],
}

const workspaces: WorkspacesResponse = {
  active: 'dev',
  tab_position: 'top',
  vertical_bar_width: 280,
  items: [
    { id: 'dev', title: 'Dev', layout: devLayout },
    {
      id: 'ops',
      title: 'Ops',
      layout: { direction: 'vertical', children: [{ size: 100, pane: { id: 'ops-main', type: 'local' } }] },
    },
  ],
}

let currentWorkspaces: WorkspacesResponse | null = workspaces
let currentDisplayConfig: { show_header: boolean; show_status_bar: boolean; task_dashboard_shortcut?: string } = {
  show_header: false,
  show_status_bar: false,
}

const mockDeleteWorkspace = vi.fn()
const mockRenameWorkspace = vi.fn()
const mockSetWorkspaceTabPosition = vi.fn()
const mockSetWorkspaceVerticalBarWidth = vi.fn()
const mockSetActiveWorkspace = vi.fn()
const mockUpdateSizes = vi.fn()
const mockSplitPane = vi.fn()
const mockClosePane = vi.fn()
const mockSwapPanes = vi.fn()
const mockCreatePane = vi.fn().mockResolvedValue(undefined)
const mockMovePane = vi.fn().mockResolvedValue(undefined)
const mockAddWorkspace = vi.fn()
const mockCreateNamedWorkspace = vi.fn().mockResolvedValue('new')
const taskEventsMock = vi.hoisted(() => ({
  onChange: null as null | ((change: unknown) => void),
  state: { store: null as unknown, status: 'connecting' as string },
}))
const mockUseBrowserNotificationPermission = vi.hoisted(() => vi.fn())
const mockUseSessionsOverview = vi.hoisted(() => vi.fn())
const mockUseGitInfoSnapshotMap = vi.hoisted(() => vi.fn())

vi.mock('./hooks/useLayout', () => ({
  useLayout: () => ({
    layout: currentWorkspaces
      ? currentWorkspaces.items.find((workspace) => workspace.id === currentWorkspaces?.active)?.layout ?? currentWorkspaces.items[0].layout
      : null,
    workspaces: currentWorkspaces,
    displayConfig: currentDisplayConfig,
    error: null,
    updateSizes: mockUpdateSizes,
    splitPane: mockSplitPane,
    closePane: mockClosePane,
    swapPanes: mockSwapPanes,
    createPane: mockCreatePane,
    movePane: mockMovePane,
    setActiveWorkspace: mockSetActiveWorkspace,
    addWorkspace: mockAddWorkspace,
    createNamedWorkspace: mockCreateNamedWorkspace,
    deleteWorkspace: mockDeleteWorkspace,
    renameWorkspace: mockRenameWorkspace,
    setWorkspaceTabPosition: mockSetWorkspaceTabPosition,
    setWorkspaceVerticalBarWidth: mockSetWorkspaceVerticalBarWidth,
  }),
}))

vi.mock('./hooks/useTaskEvents', () => ({
  useTaskEvents: (onChange: (change: unknown) => void) => {
    taskEventsMock.onChange = onChange
    return taskEventsMock.state
  },
}))

// Delivers one frame of /ws/events to the App, through the same
// reducer the real hook uses.
function emitTaskFrame(frame: unknown) {
  const before = taskEventsMock.state.store as TaskEventStore | null
  const result = applyTaskEventFrame(before, frame)
  if (!result.ok) throw new Error(result.reason)
  taskEventsMock.state = { store: result.store, status: 'live' }
  act(() => {
    taskEventsMock.onChange?.({ before, frame: result.frame, after: result.store })
  })
}

let taskFrameSeq = 0

function emitTaskSnapshot(tasks: unknown[], hosts: unknown[] = [{ name: '', status: 'ok' }]) {
  taskFrameSeq += 10
  emitTaskFrame({ type: 'snapshot', epoch: 'e0', seq: taskFrameSeq, hosts, tasks, availability: [], host_tools: [] })
}

function emitTaskChange(op: 'added' | 'changed' | 'removed', task: unknown, prevState?: string) {
  taskFrameSeq += 1
  emitTaskFrame({ type: 'task', epoch: 'e0', seq: taskFrameSeq, op, task, ...(prevState ? { prev_state: prevState } : {}) })
}

function paneTask(id: string, paneId: string, state = 'busy', extra: Record<string, unknown> = {}) {
  return {
    id,
    host: '',
    agent: 'claude',
    session_id: id,
    cwd: '/workspace/user/project',
    state,
    location: { kind: 'outside', pane_id: paneId, attachable: false },
    ...extra,
  }
}

function waitingTask(id: string, paneId: string, waitId: string) {
  return paneTask(id, paneId, 'wait', { waiting_for: 'input needed', wait_id: waitId })
}

// Plan stage 3: two panes, one in each workspace, show one tmux session.
const sharedSessionWorkspaces: WorkspacesResponse = {
  ...workspaces,
  items: [
    { id: 'dev', title: 'Dev', layout: { direction: 'vertical', children: [{ size: 100, pane: { id: 'tm-dev', type: 'tmux', tmux_session: 'shared' } }] } },
    { id: 'ops', title: 'Ops', layout: { direction: 'vertical', children: [{ size: 100, pane: { id: 'tm-ops', type: 'tmux', tmux_session: 'shared' } }] } },
  ],
}

function sharedSessionTask(id: string, state = 'busy', extra: Record<string, unknown> = {}) {
  return { ...paneTask(id, '', state, extra), location: { kind: 'tmux', tmux_session: 'shared', attachable: true } }
}

vi.mock('./hooks/useBrowserNotificationPermission', () => ({
  useBrowserNotificationPermission: mockUseBrowserNotificationPermission,
}))

vi.mock('./hooks/useSessionsOverview', () => ({
  useSessionsOverview: mockUseSessionsOverview,
}))

vi.mock('./hooks/useGitInfo', () => ({
  useGitInfoSnapshotMap: mockUseGitInfoSnapshotMap,
}))

const mockUseAgentBoardEnabled = vi.hoisted(() => vi.fn())

vi.mock('./hooks/useAgentBoardEnabled', () => ({
  useAgentBoardEnabled: mockUseAgentBoardEnabled,
}))

// Held in a box rather than returned literally so a test can open the settings
// dialog, which is the only way into the add-SSH-host flow below. Everything
// else in this file relies on the closed-dialog defaults, so each test that
// changes it restores them afterwards.
const paneSettings = vi.hoisted(() => {
  const defaults = () => ({
    isOpen: false,
    currentPane: null as { id: string, type: string, connection?: string } | null,
    sshConnectionNames: [] as string[],
    saveError: null as string | null,
    isSaving: false,
    openSettings: vi.fn(),
    closeSettings: vi.fn(),
    saveSettings: vi.fn(),
    addSSHConfigHost: vi.fn(),
    detectShell: vi.fn(),
    browseDirectories: vi.fn(),
  })
  return { defaults, value: defaults() }
})

vi.mock('./hooks/usePaneSettings', () => ({
  usePaneSettings: () => paneSettings.value,
}))

const mockUseTasks = vi.hoisted(() => vi.fn())

vi.mock('./hooks/useTasks', async importOriginal => ({
  ...await importOriginal<typeof import('./hooks/useTasks')>(),
  TASKS_POLL_INTERVAL_MS: 10000,
  useTasks: mockUseTasks,
}))

function tasksStateWith(tasks: unknown[]) {
  return {
    data: { hosts: [{ name: '', status: 'ok' }, { name: 'dev-server', status: 'ok' }], tasks },
    error: null,
    loading: false,
    updatedAt: null,
    refresh: vi.fn(),
    reconnect: vi.fn(),
    codexHook: vi.fn().mockResolvedValue({ ok: true, launched: { status: 'absent' } }),
    setCodexHookAuto: vi.fn().mockResolvedValue({ ok: false, error: 'not stubbed' }),
  }
}

beforeEach(() => {
  mockUseTasks.mockReturnValue(tasksStateWith([]))
  taskEventsMock.state = { store: null, status: 'connecting' }
  taskEventsMock.onChange = null
  window.sessionStorage.clear()
  window.localStorage.clear()
})

// Issue #404: a pane whose task waits on a codex permission request.
describe('codex permission waits in a pane', () => {
  function permissionTask(id: string, paneId: string, waitId: string) {
    return paneTask(id, paneId, 'wait', { agent: 'codex', waiting_for: 'a permission request from codex', wait_id: waitId })
  }

  beforeEach(() => {
    mockUseBrowserNotificationPermission.mockImplementation(() => {})
    mockUseSessionsOverview.mockReturnValue({})
    mockUseGitInfoSnapshotMap.mockReturnValue({})
    mockUseAgentBoardEnabled.mockReturnValue(false)
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      const waits = ctx?.approval?.waits(pane.id) ?? []
      return (
        <div data-pane-id={pane.id} data-approval={waits.map((task) => task.id).join(',')}>
          <button onClick={() => ctx?.clearPaneAttention(pane.id)}>Clear {pane.id}</button>
          <button onClick={() => void ctx?.approval?.inputGiven(waits[0])}>Input given {pane.id}</button>
          <button onClick={() => ctx?.approval?.review(waits[0].id)}>Review {pane.id}</button>
        </div>
      )
    })
  })

  afterEach(() => {
    mockUseBrowserNotificationPermission.mockReset()
    mockUseSessionsOverview.mockReset()
    mockUseGitInfoSnapshotMap.mockReset()
    mockUseAgentBoardEnabled.mockReset()
    mockTerminalPane.mockReset()
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => <div data-pane-id={pane.id} />)
    vi.unstubAllGlobals()
    currentWorkspaces = workspaces
  })

  const approval = (paneId: string) => document.querySelector(`[data-pane-id="${paneId}"]`)?.getAttribute('data-approval')

  it('gives each pane the permission waits of the tasks it runs, kept while its attention is cleared', () => {
    render(<App />)
    emitTaskSnapshot([
      permissionTask('a', 'main', 'w1-a'),
      permissionTask('b', 'main', 'w1-b'),
      waitingTask('q', 'side', 'w1-q'),
    ])
    expect(approval('main')).toBe('a,b')
    expect(approval('side')).toBe('')

    fireEvent.click(screen.getByRole('button', { name: 'Clear main' }))
    expect(approval('main')).toBe('a,b')
  })

  it('gives every pane showing the task its permission wait when two panes show its tmux session', () => {
    currentWorkspaces = {
      ...workspaces,
      items: [{ id: 'dev', title: 'Dev', layout: { direction: 'horizontal', children: [
        { size: 50, pane: { id: 'tm-left', type: 'tmux', tmux_session: 'shared' } },
        { size: 50, pane: { id: 'tm-right', type: 'tmux', tmux_session: 'shared' } },
      ] } }],
    }
    render(<App />)
    emitTaskSnapshot([sharedSessionTask('a', 'wait', {
      agent: 'codex', waiting_for: 'a permission request from codex', wait_id: 'w1-a',
    })])
    expect(approval('tm-left')).toBe('a')
    expect(approval('tm-right')).toBe('a')
  })

  it('goes when the turn ends', () => {
    render(<App />)
    emitTaskSnapshot([permissionTask('a', 'main', 'w1-a')])
    expect(approval('main')).toBe('a')

    emitTaskChange('changed', paneTask('a', 'main', 'busy', { agent: 'codex' }), 'wait')
    expect(approval('main')).toBe('')
  })

  it('marks the input given through the Tasks API and stops offering it', async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 204 }))
    vi.stubGlobal('fetch', fetchMock)
    render(<App />)
    emitTaskSnapshot([permissionTask('a', 'main', 'w1-a')])

    fireEvent.click(screen.getByRole('button', { name: 'Input given main' }))

    await waitFor(() => expect(approval('main')).toBe(''))
    expect(fetchMock).toHaveBeenCalledWith('/api/tasks/input-given', expect.objectContaining({
      method: 'POST',
      body: JSON.stringify({ wait_signature: 'w1-a', host: '' }),
    }))
  })

  it('keeps offering it when marking the input given fails', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('boom', { status: 500 })))
    render(<App />)
    emitTaskSnapshot([permissionTask('a', 'main', 'w1-a')])

    fireEvent.click(screen.getByRole('button', { name: 'Input given main' }))

    await waitFor(() => expect(fetch).toHaveBeenCalled())
    expect(approval('main')).toBe('a')
  })

  it('counts in the Tasks button only the waits the Attention queue shows', () => {
    const state = tasksStateWith([
      paneTask('a', 'main', 'wait'),
      { ...paneTask('b', 'side', 'wait'), host: 'dev-server' },
    ])
    mockUseTasks.mockReturnValue({ ...state, data: { ...state.data, hosts: [{ name: '', status: 'ok' }, { name: 'dev-server', status: 'error' }] } })
    render(<App />)
    expect(screen.getByRole('button', { name: /^Tasks, 1 waiting/ })).toBeInTheDocument()
  })

  it('stops offering a wait the dashboard marked input given', () => {
    mockUseTasks.mockReturnValue({ ...tasksStateWith([]), inputGivenWaits: new Set(['w1-a']) })
    render(<App />)
    emitTaskSnapshot([permissionTask('a', 'main', 'w1-a'), permissionTask('b', 'side', 'w1-b')])

    expect(approval('main')).toBe('')
    expect(approval('side')).toBe('b')
  })

  it('stops showing a wait in Tasks once a pane marked it input given', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(null, { status: 204 })))
    mockUseTasks.mockReturnValue(tasksStateWith([paneTask('a', 'main', 'busy', { agent: 'codex' })]))
    render(<App />)
    emitTaskSnapshot([permissionTask('a', 'main', 'w1-a')])
    expect(screen.getByRole('button', { name: /^Tasks, 1 waiting/ })).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Input given main' }))

    await waitFor(() => expect(screen.getByRole('button', { name: 'Tasks' })).toBeInTheDocument())
  })

  it('goes while the event stream is lost', () => {
    const { rerender } = render(<App />)
    emitTaskSnapshot([permissionTask('a', 'main', 'w1-a')])
    expect(approval('main')).toBe('a')

    taskEventsMock.state = { store: null, status: 'offline' }
    rerender(<App />)
    expect(approval('main')).toBe('')
  })

  it('opens the dashboard on the task for Review in Tasks', async () => {
    mockUseTasks.mockReturnValue(tasksStateWith([paneTask('a', 'main', 'busy', { agent: 'codex' })]))
    render(<App />)
    emitTaskSnapshot([permissionTask('a', 'main', 'w1-a')])

    fireEvent.click(screen.getByRole('button', { name: 'Review main' }))

    const card = await screen.findByTestId('task-card-a')
    await waitFor(() => expect(card).toHaveAttribute('data-selected', 'true'))
  })
})

describe('App workspace deletion', () => {
  let originalNotification: typeof Notification | undefined
  let notificationInstance: { onclick: (() => void) | null; close: ReturnType<typeof vi.fn> } | null

  beforeEach(() => {
    originalNotification = window.Notification
    mockUseBrowserNotificationPermission.mockImplementation(() => {})
    mockUseSessionsOverview.mockReturnValue({})
    mockUseGitInfoSnapshotMap.mockReturnValue({})
    mockUseAgentBoardEnabled.mockReturnValue(false)
    notificationInstance = null
    vi.stubGlobal('Notification', vi.fn(function MockNotification(this: Notification) {
      notificationInstance = {
        onclick: null,
        close: vi.fn(),
      }
      return notificationInstance as unknown as Notification
    }) as unknown as typeof Notification)
    Object.defineProperty(window.Notification, 'permission', {
      configurable: true,
      value: 'granted',
    })
    Object.defineProperty(window.Notification, 'requestPermission', {
      configurable: true,
      value: vi.fn().mockResolvedValue('granted'),
    })
  })

  afterEach(() => {
    mockDeleteWorkspace.mockClear()
    mockRenameWorkspace.mockClear()
    mockSetWorkspaceTabPosition.mockClear()
    mockSetWorkspaceVerticalBarWidth.mockClear()
    mockSetActiveWorkspace.mockClear()
    mockUpdateSizes.mockClear()
    mockSplitPane.mockClear()
    mockClosePane.mockClear()
    mockSwapPanes.mockClear()
    mockCreatePane.mockClear()
    mockMovePane.mockClear()
    mockAddWorkspace.mockClear()
    mockTerminalPane.mockClear()
    mockUseBrowserNotificationPermission.mockReset()
    mockUseSessionsOverview.mockReset()
    mockUseGitInfoSnapshotMap.mockReset()
    mockUseAgentBoardEnabled.mockReset()
    currentWorkspaces = workspaces
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    if (originalNotification === undefined) {
      // @ts-expect-error test cleanup
      delete window.Notification
    } else {
      window.Notification = originalNotification
    }
  })


  it('does not mount inactive workspace panes or background readers that would consume hidden output', () => {
    render(<App />)

    expect(mockTerminalPane).toHaveBeenCalledWith(
      expect.objectContaining({ pane: expect.objectContaining({ id: 'main' }) }),
      expect.anything(),
    )
    expect(mockTerminalPane).not.toHaveBeenCalledWith(
      expect.objectContaining({ pane: expect.objectContaining({ id: 'ops-main' }) }),
      expect.anything(),
    )
  })

  it('renders workspace summaries in the tabs and opens integrated details', () => {
    mockUseSessionsOverview.mockReturnValue({
      main: { id: 'main', type: 'local', title: 'Main', state: 'connected' },
      side: { id: 'side', type: 'local', title: 'Side', state: 'disconnected' },
      'ops-main': { id: 'ops-main', type: 'local', title: 'Ops Main', state: 'exited' },
    })
    mockUseGitInfoSnapshotMap.mockReturnValue({
      main: { is_git: true, repo: 'panemux', branch: 'feature/dashboard', pr_number: 42, pr_url: 'https://github.com/example/panemux/pull/42' },
    })

    render(<App />)

    expect(screen.getByText('2 panes · 1 up · 1 down')).toBeInTheDocument()
    fireEvent.mouseEnter(screen.getByRole('tab', { name: /^Dev\b/ }))
    expect(screen.getByRole('region', { name: 'Dev workspace details' })).toBeInTheDocument()
    expect(screen.getByText('Main')).toBeInTheDocument()
    expect(screen.getByText('feature/dashboard')).toBeInTheDocument()
    expect(screen.getByText('PR #42')).toBeInTheDocument()
  })

  it('switches workspace from the integrated details panel', () => {
    mockUseSessionsOverview.mockReturnValue({
      'ops-main': { id: 'ops-main', type: 'local', title: 'Ops Main', state: 'connected' },
    })
    render(<App />)

    fireEvent.mouseEnter(screen.getByRole('tab', { name: /^Ops\b/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Open pane Ops Main in Ops' }))

    expect(mockSetActiveWorkspace).toHaveBeenCalledWith('ops')
  })

  it('focuses the pane when a pane summary is selected in the active workspace', async () => {
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => (
      <div data-pane-id={pane.id}>
        <button type="button">Focus target {pane.id}</button>
      </div>
    ))

    render(<App />)
    fireEvent.mouseEnter(screen.getByRole('tab', { name: /^Dev\b/ }))
    fireEvent.click(screen.getByRole('button', { name: /Open pane main in Dev/i }))

    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Focus target main' })).toHaveFocus()
    })
    expect(screen.getByRole('button', { name: /Open pane main in Dev/i })).toHaveStyle({
      background: 'rgba(86, 156, 214, 0.16)',
    })
  })

  it('prefers the xterm focus target over header buttons when focusing from a pane summary', async () => {
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => (
      <div data-pane-id={pane.id}>
        <button type="button">Header action {pane.id}</button>
        <textarea className="xterm-helper-textarea" aria-label={`Terminal focus ${pane.id}`} />
      </div>
    ))

    render(<App />)
    fireEvent.mouseEnter(screen.getByRole('tab', { name: /^Dev\b/ }))
    fireEvent.click(screen.getByRole('button', { name: /Open pane main in Dev/i }))

    await waitFor(() => {
      expect(screen.getByLabelText('Terminal focus main')).toHaveFocus()
    })
  })

  it('asks in the app\'s own dialog before deleting a workspace, and does not block on window.confirm', () => {
    const nativeConfirm = vi.spyOn(window, 'confirm').mockReturnValue(true)

    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Delete Dev workspace' }))

    expect(nativeConfirm).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog', { name: 'Delete workspace' })).toBeDefined()
    expect(screen.getByText(/Delete workspace "Dev"\?/)).toBeDefined()
    // Nothing is deleted by the question itself.
    expect(mockDeleteWorkspace).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Delete' }))

    expect(mockDeleteWorkspace).toHaveBeenCalledWith('dev')
    expect(screen.queryByRole('dialog', { name: 'Delete workspace' })).toBeNull()
  })

  it('keeps the workspace when the delete confirmation is cancelled', () => {
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Delete Dev workspace' }))
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))

    expect(mockDeleteWorkspace).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog', { name: 'Delete workspace' })).toBeNull()
  })

  it('keeps the workspace when the delete confirmation is dismissed with Escape', () => {
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Delete Dev workspace' }))

    // Asserting the dialog is up before dismissing it is what makes this a
    // test of the dialog rather than of nothing: "delete was not called" is
    // equally true of a build that never asked in the first place.
    expect(screen.getByRole('dialog', { name: 'Delete workspace' })).toBeDefined()

    fireEvent.keyDown(window, { key: 'Escape' })

    expect(mockDeleteWorkspace).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog', { name: 'Delete workspace' })).toBeNull()
  })

  it('creates a default local pane to the right of the current pane', async () => {
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return (
        <div data-pane-id={pane.id}>
          <button onClick={() => ctx?.onCreatePaneBeside(pane.id, 'right')}>Add right of {pane.id}</button>
        </div>
      )
    })

    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Add right of main' }))

    expect(mockCreatePane).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'local', id: expect.any(String) }),
      { type: 'pane-edge', targetPaneId: 'main', edge: 'right' },
    )
  })

  it('preserves maximize state per workspace when switching tabs', () => {
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      const maximized = ctx?.maximizedPaneId === pane.id
      return (
        <div data-pane-id={pane.id} data-maximized={maximized ? 'true' : 'false'}>
          <button onClick={() => ctx?.onMaximize(maximized ? null : pane.id)}>
            Toggle maximize {pane.id}
          </button>
        </div>
      )
    })

    const { rerender } = render(<App />)

    fireEvent.click(screen.getByRole('button', { name: 'Toggle maximize main' }))
    expect(screen.getByText('Toggle maximize main').closest('[data-pane-id="main"]')).toHaveAttribute('data-maximized', 'true')

    currentWorkspaces = { ...workspaces, active: 'ops' }
    rerender(<App />)

    expect(screen.getByText('Toggle maximize ops-main').closest('[data-pane-id="ops-main"]')).toHaveAttribute('data-maximized', 'false')

    fireEvent.click(screen.getByRole('button', { name: 'Toggle maximize ops-main' }))
    expect(screen.getByText('Toggle maximize ops-main').closest('[data-pane-id="ops-main"]')).toHaveAttribute('data-maximized', 'true')

    currentWorkspaces = workspaces
    rerender(<App />)

    expect(screen.getByText('Toggle maximize main').closest('[data-pane-id="main"]')).toHaveAttribute('data-maximized', 'true')

    currentWorkspaces = { ...workspaces, active: 'ops' }
    rerender(<App />)

    expect(screen.getByText('Toggle maximize ops-main').closest('[data-pane-id="ops-main"]')).toHaveAttribute('data-maximized', 'true')
  })

  it('drops maximize state for workspaces that no longer exist', () => {
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      const maximized = ctx?.maximizedPaneId === pane.id
      return (
        <div data-pane-id={pane.id} data-maximized={maximized ? 'true' : 'false'}>
          <button onClick={() => ctx?.onMaximize(maximized ? null : pane.id)}>
            Toggle maximize {pane.id}
          </button>
        </div>
      )
    })

    const { rerender } = render(<App />)

    currentWorkspaces = { ...workspaces, active: 'ops' }
    rerender(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Toggle maximize ops-main' }))
    expect(screen.getByText('Toggle maximize ops-main').closest('[data-pane-id="ops-main"]')).toHaveAttribute('data-maximized', 'true')

    currentWorkspaces = {
      ...workspaces,
      active: 'dev',
      items: [workspaces.items[0]],
    }
    rerender(<App />)

    currentWorkspaces = { ...workspaces, active: 'ops' }
    rerender(<App />)

    expect(screen.getByText('Toggle maximize ops-main').closest('[data-pane-id="ops-main"]')).toHaveAttribute('data-maximized', 'false')
  })

  it('shows a user-visible error when creating a pane fails', async () => {
    mockCreatePane.mockRejectedValueOnce(new Error('HTTP 500'))
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return (
        <div data-pane-id={pane.id}>
          <button onClick={() => ctx?.onCreatePaneBeside(pane.id, 'right')}>Add right of {pane.id}</button>
        </div>
      )
    })

    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Add right of main' }))

    expect(await screen.findByText('Failed to create terminal: HTTP 500')).toBeInTheDocument()
  })

  it('dismisses the create pane error banner when requested', async () => {
    mockCreatePane.mockRejectedValueOnce(new Error('HTTP 500'))
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return (
        <div data-pane-id={pane.id}>
          <button onClick={() => ctx?.onCreatePaneBeside(pane.id, 'right')}>Add right of {pane.id}</button>
        </div>
      )
    })

    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Add right of main' }))

    expect(await screen.findByRole('alert')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss create terminal error' }))

    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('shows a generic create error when the rejection is not an Error instance', async () => {
    mockCreatePane.mockRejectedValueOnce('boom')
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return (
        <div data-pane-id={pane.id}>
          <button onClick={() => ctx?.onCreatePaneBeside(pane.id, 'right')}>Add right of {pane.id}</button>
        </div>
      )
    })

    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Add right of main' }))

    expect(await screen.findByText('Failed to create terminal: Something went wrong')).toBeInTheDocument()
  })

  it('passes workspace rename from edit-mode tabs', () => {
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Rename Dev workspace' }))
    const input = screen.getByLabelText('Workspace name')
    fireEvent.change(input, { target: { value: 'Development' } })
    fireEvent.keyDown(input, { key: 'Enter' })

    expect(mockRenameWorkspace).toHaveBeenCalledWith('dev', 'Development')
  })

  it('passes workspace tab position changes from edit-mode tabs', () => {
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Place workspace tabs on right' }))

    expect(mockSetWorkspaceTabPosition).toHaveBeenCalledWith('right')
  })

  it('passes vertical workspace bar width changes from the resizer', () => {
    currentWorkspaces = { ...workspaces, tab_position: 'left' }
    render(<App />)

    const resizer = screen.getByTestId('workspace-bar-resizer')
    fireEvent.mouseDown(resizer, { clientX: 280 })
    fireEvent.mouseMove(window, { clientX: 320 })
    fireEvent.mouseUp(window)

    expect(mockSetWorkspaceVerticalBarWidth).toHaveBeenCalledWith(320)
  })

  it('moves a dragged pane to another workspace tab', () => {
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return <button onMouseDown={() => ctx?.setDragSourcePaneId(pane.id)}>Start drag {pane.id}</button>
    })

    render(<App />)
    fireEvent.mouseDown(screen.getByRole('button', { name: 'Start drag main' }), { button: 0 })
    fireEvent.mouseEnter(screen.getByRole('tab', { name: /^Ops\b/ }))
    fireEvent.mouseUp(screen.getByRole('tab', { name: /^Ops\b/ }))

    expect(mockMovePane).toHaveBeenCalledWith('main', { type: 'workspace-tab', workspaceId: 'ops' })
  })

  it('shows a user-visible error when moving a pane fails to persist', async () => {
    mockMovePane.mockRejectedValueOnce(new Error('HTTP 500'))
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return <button onClick={() => ctx?.onMovePaneToWorkspaceEdge(pane.id, 'left')}>Move {pane.id}</button>
    })

    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Move main' }))

    expect(mockMovePane).toHaveBeenCalledWith('main', { type: 'workspace-edge', edge: 'left' })
    expect(await screen.findByText('Failed to move terminal: HTTP 500')).toBeInTheDocument()
  })

  it('dismisses the move error banner when requested', async () => {
    mockMovePane.mockRejectedValueOnce(new Error('HTTP 500'))
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return <button onClick={() => ctx?.onMovePaneToWorkspaceEdge(pane.id, 'left')}>Move {pane.id}</button>
    })

    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Move main' }))

    expect(await screen.findByRole('alert')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Dismiss move error' }))

    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('shows a generic move error when the rejection is not an Error instance', async () => {
    mockMovePane.mockRejectedValueOnce('boom')
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return <button onClick={() => ctx?.onMovePaneToWorkspaceEdge(pane.id, 'left')}>Move {pane.id}</button>
    })

    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Move main' }))

    expect(await screen.findByText('Failed to move terminal: Something went wrong')).toBeInTheDocument()
  })

  it('marks an inactive workspace when a task in one of its panes starts waiting', () => {
    currentWorkspaces = { ...workspaces, active: 'ops' }
    render(<App />)
    emitTaskSnapshot([paneTask('a', 'main')])
    expect(screen.getByRole('tab', { name: /^Dev\b/ })).not.toHaveAttribute('data-attention')

    emitTaskChange('changed', waitingTask('a', 'main', 'w1-a'), 'busy')

    expect(screen.getByRole('tab', { name: /^Dev\b/ })).toHaveAttribute('data-attention', 'true')
    expect(screen.getByRole('tab', { name: /^Ops\b/ })).not.toHaveAttribute('data-attention')
  })

  it('marks every pane and workspace showing a task two panes show, and notifies only when neither is on screen', () => {
    vi.spyOn(document, 'hasFocus').mockReturnValue(true)
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return <div data-pane-id={pane.id} data-attention={ctx?.hasPaneAttention(pane.id) ? 'true' : undefined} />
    })
    currentWorkspaces = sharedSessionWorkspaces
    render(<App />)
    emitTaskSnapshot([sharedSessionTask('a')])
    emitTaskChange('changed', sharedSessionTask('a', 'wait', { waiting_for: 'input needed', wait_id: 'w1-a' }), 'busy')

    // tm-dev is on screen: not notified, and the pane is marked.
    expect(window.Notification).not.toHaveBeenCalled()
    expect(document.querySelector('[data-pane-id="tm-dev"]')).toHaveAttribute('data-attention', 'true')
    // tm-ops, in the inactive workspace, is marked too.
    expect(screen.getByRole('tab', { name: /^Ops\b/ })).toHaveAttribute('data-attention', 'true')
  })

  it('notifies a wait of a task two panes show when neither pane is on screen', () => {
    vi.spyOn(document, 'hasFocus').mockReturnValue(true)
    currentWorkspaces = {
      ...sharedSessionWorkspaces,
      active: 'logs',
      items: [...sharedSessionWorkspaces.items, {
        id: 'logs', title: 'Logs', layout: { direction: 'vertical', children: [{ size: 100, pane: { id: 'logs-main', type: 'local' } }] },
      }],
    }
    render(<App />)
    emitTaskSnapshot([sharedSessionTask('a')])
    emitTaskChange('changed', sharedSessionTask('a', 'wait', { waiting_for: 'input needed', wait_id: 'w1-a' }), 'busy')

    expect(window.Notification).toHaveBeenCalledTimes(1)
    expect(screen.getByRole('tab', { name: /^Dev\b/ })).toHaveAttribute('data-attention', 'true')
    expect(screen.getByRole('tab', { name: /^Ops\b/ })).toHaveAttribute('data-attention', 'true')
  })

  it('notifies a hidden wait once, tagged with its wait ID and without what it waits for', () => {
    currentWorkspaces = { ...workspaces, active: 'ops' }
    render(<App />)
    emitTaskSnapshot([paneTask('a', 'main')])
    emitTaskChange('changed', waitingTask('a', 'main', 'w1-a'), 'busy')

    expect(window.Notification).toHaveBeenCalledTimes(1)
    expect(window.Notification).toHaveBeenCalledWith('Agent waiting', { body: 'claude on Local: project', tag: 'w1-a' })

    // A reconnect's snapshot carries the same wait: not notified again.
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a')])
    expect(window.Notification).toHaveBeenCalledTimes(1)

    // A later wait of the same task is.
    emitTaskChange('changed', paneTask('a', 'main'), 'wait')
    emitTaskChange('changed', waitingTask('a', 'main', 'w1-b'), 'busy')
    expect(window.Notification).toHaveBeenCalledTimes(2)
    expect(window.Notification).toHaveBeenLastCalledWith('Agent waiting', { body: 'claude on Local: project', tag: 'w1-b' })
  })

  it('does not notify a wait again after the tab reloads', () => {
    currentWorkspaces = { ...workspaces, active: 'ops' }
    const { unmount } = render(<App />)
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a')])
    expect(window.Notification).toHaveBeenCalledTimes(1)
    unmount()

    taskEventsMock.state = { store: null, status: 'connecting' }
    render(<App />)
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a'), waitingTask('b', 'side', 'w1-b')])
    expect(window.Notification).toHaveBeenCalledTimes(2)
    expect(window.Notification).toHaveBeenLastCalledWith('Agent waiting', expect.objectContaining({ tag: 'w1-b' }))
  })

  it('reveals the pane when the notification is clicked: its workspace, out from behind a maximized pane', () => {
    const focusSpy = vi.spyOn(window, 'focus').mockImplementation(() => {})
    mockSetActiveWorkspace.mockResolvedValue(undefined)
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return (
        <div
          data-pane-id={pane.id}
          data-maximized={ctx?.maximizedPaneId === pane.id ? 'true' : 'false'}
          data-attention={ctx?.hasPaneAttention(pane.id) ? 'true' : undefined}
        >
          <button onClick={() => ctx?.onMaximize(pane.id)}>Maximize {pane.id}</button>
        </div>
      )
    })
    vi.spyOn(document, 'hasFocus').mockReturnValue(true)

    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Maximize side' }))
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a')])
    expect(window.Notification).toHaveBeenCalledTimes(1)
    expect(document.querySelector('[data-pane-id="main"]')).toHaveAttribute('data-attention', 'true')

    act(() => notificationInstance?.onclick?.())

    expect(focusSpy).toHaveBeenCalled()
    expect(mockSetActiveWorkspace).toHaveBeenCalledWith('dev')
    expect(notificationInstance?.close).toHaveBeenCalled()
    expect(document.querySelector('[data-pane-id="side"]')).toHaveAttribute('data-maximized', 'false')
    expect(document.querySelector('[data-pane-id="main"]')).not.toHaveAttribute('data-attention')
    expect(document.querySelector('[data-pane-id="main"]')).toHaveClass('panemux-pane-task-flash')
  })

  it('logs workspace switch failures from notification clicks', async () => {
    currentWorkspaces = { ...workspaces, active: 'ops' }
    const switchError = new Error('switch failed')
    const consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.spyOn(window, 'focus').mockImplementation(() => {})
    mockSetActiveWorkspace.mockRejectedValueOnce(switchError)

    render(<App />)
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a')])
    act(() => notificationInstance?.onclick?.())
    await Promise.resolve()

    expect(consoleErrorSpy).toHaveBeenCalledWith(switchError)
  })

  it('does not notify a wait whose pane is on screen while the browser is active, but still marks the pane', () => {
    vi.spyOn(document, 'hasFocus').mockReturnValue(true)
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return <div data-pane-id={pane.id} data-attention={ctx?.hasPaneAttention(pane.id) ? 'true' : undefined} />
    })

    render(<App />)
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a')])

    expect(window.Notification).not.toHaveBeenCalled()
    expect(document.querySelector('[data-pane-id="main"]')).toHaveAttribute('data-attention', 'true')
    expect(screen.getByRole('tab', { name: /^Dev\b/ })).not.toHaveAttribute('data-attention')
  })

  it('does not notify a wait that starts before the workspaces are loaded, even once they are', () => {
    vi.spyOn(document, 'hasFocus').mockReturnValue(true)
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return <div data-pane-id={pane.id} data-attention={ctx?.hasPaneAttention(pane.id) ? 'true' : undefined} />
    })
    currentWorkspaces = null

    const { rerender } = render(<App />)
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a')])
    currentWorkspaces = workspaces
    rerender(<App />)

    expect(window.Notification).not.toHaveBeenCalled()
    expect(document.querySelector('[data-pane-id="main"]')).toHaveAttribute('data-attention', 'true')
  })

  it('neither notifies nor marks a wait its host has not answered for, and marks the one still there once it does', () => {
    vi.spyOn(document, 'hasFocus').mockReturnValue(false)
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return <div data-pane-id={pane.id} data-attention={ctx?.hasPaneAttention(pane.id) ? 'true' : undefined} />
    })

    render(<App />)
    // Observation resumed: the snapshot keeps what was last observed, with
    // the host not answered yet.
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-stale'), waitingTask('b', 'side', 'w1-b')], [{ name: '', status: 'pending' }])
    expect(document.querySelector('[data-pane-id="main"]')).not.toHaveAttribute('data-attention')
    expect(document.querySelector('[data-pane-id="side"]')).not.toHaveAttribute('data-attention')

    // The host answers: its status first, then that the stale wait had ended.
    taskFrameSeq += 1
    emitTaskFrame({ type: 'host', epoch: 'e0', seq: taskFrameSeq, op: 'changed', host: { name: '', status: 'ok' } })
    emitTaskChange('changed', paneTask('a', 'main'), 'wait')

    expect(window.Notification).not.toHaveBeenCalled()
    expect(document.querySelector('[data-pane-id="main"]')).not.toHaveAttribute('data-attention')
    expect(document.querySelector('[data-pane-id="side"]')).toHaveAttribute('data-attention', 'true')
  })

  it('resolves a notification click against where the task is shown at the click', () => {
    vi.spyOn(window, 'focus').mockImplementation(() => {})
    vi.spyOn(document, 'hasFocus').mockReturnValue(false)

    render(<App />)
    emitTaskSnapshot([waitingTask('a', 'nowhere', 'w1-a')])
    expect(window.Notification).toHaveBeenCalledTimes(1)
    emitTaskChange('changed', waitingTask('a', 'side', 'w1-a'), 'wait')

    act(() => notificationInstance?.onclick?.())

    expect(mockSetActiveWorkspace).toHaveBeenCalledWith('dev')
    expect(screen.queryByTestId('task-card-a')).not.toBeInTheDocument()
  })

  it('notifies a wait whose pane is on screen when the browser is not active', () => {
    vi.spyOn(document, 'hasFocus').mockReturnValue(false)
    render(<App />)
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a')])
    expect(window.Notification).toHaveBeenCalledTimes(1)
  })

  it('marks the pane but neither notifies nor asks for permission when it is not granted', () => {
    currentWorkspaces = { ...workspaces, active: 'ops' }
    Object.defineProperty(window.Notification, 'permission', {
      configurable: true,
      value: 'default',
    })

    render(<App />)
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a')])

    expect(window.Notification.requestPermission).not.toHaveBeenCalled()
    expect(window.Notification).not.toHaveBeenCalled()
    expect(screen.getByRole('tab', { name: /^Dev\b/ })).toHaveAttribute('data-attention', 'true')
  })

  it('clears the attention when the wait ends wherever it was answered, and while it reads unknown', () => {
    currentWorkspaces = { ...workspaces, active: 'ops' }
    render(<App />)
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a')])
    const dev = () => screen.getByRole('tab', { name: /^Dev\b/ })
    expect(dev()).toHaveAttribute('data-attention', 'true')

    emitTaskChange('changed', paneTask('a', 'main', 'unknown'), 'wait')
    expect(dev()).not.toHaveAttribute('data-attention')
    emitTaskChange('changed', waitingTask('a', 'main', 'w1-a'), 'unknown')
    expect(dev()).toHaveAttribute('data-attention', 'true')

    emitTaskChange('changed', paneTask('a', 'main', 'busy'), 'wait')
    expect(dev()).not.toHaveAttribute('data-attention')

    emitTaskChange('changed', waitingTask('a', 'main', 'w1-b'), 'busy')
    expect(dev()).toHaveAttribute('data-attention', 'true')
    emitTaskChange('removed', waitingTask('a', 'main', 'w1-b'), 'wait')
    expect(dev()).not.toHaveAttribute('data-attention')
  })

  it('keeps a pane marked while another task in it still waits', () => {
    currentWorkspaces = { ...workspaces, active: 'ops' }
    render(<App />)
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a'), waitingTask('b', 'main', 'w1-b')])

    emitTaskChange('changed', paneTask('a', 'main', 'idle'), 'wait')
    expect(screen.getByRole('tab', { name: /^Dev\b/ })).toHaveAttribute('data-attention', 'true')

    emitTaskChange('changed', paneTask('b', 'main', 'idle'), 'wait')
    expect(screen.getByRole('tab', { name: /^Dev\b/ })).not.toHaveAttribute('data-attention')
  })

  it('notifies a waiting task no pane shows, and opens the dashboard on it when clicked', async () => {
    vi.spyOn(window, 'focus').mockImplementation(() => {})
    const daemonTask = {
      id: 'local:codex:d1', host: '', agent: 'codex', session_id: 'd1', cwd: '/workspace/user/other',
      state: 'wait', waiting_for: 'input needed', wait_id: 'e1-e0-3',
      location: { kind: 'daemon', attachable: false },
    }
    mockUseTasks.mockReturnValue(tasksStateWith([{ ...daemonTask, state: 'busy', waiting_for: undefined, wait_id: undefined }, paneTask('hidden', 'nowhere', 'busy', { host: 'dev-server', labels: ['hidden-label'] })]))

    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    fireEvent.change(screen.getByLabelText('Filter tasks'), { target: { value: 'hidden' } })
    fireEvent.change(screen.getByLabelText('Show host'), { target: { value: 'dev-server' } })
    fireEvent.change(screen.getByLabelText('Show label'), { target: { value: 'hidden-label' } })
    fireEvent.change(screen.getByLabelText('Group tasks by'), { target: { value: 'host' } })
    fireEvent.click(screen.getByLabelText('Show done'))
    fireEvent.click(screen.getByRole('button', { name: 'Workspaces' }))
    emitTaskSnapshot([daemonTask])
    expect(window.Notification).toHaveBeenCalledWith('Agent waiting', { body: 'codex on Local: other', tag: 'e1-e0-3' })

    act(() => notificationInstance?.onclick?.())

    const card = await screen.findByTestId('task-card-local:codex:d1')
    await waitFor(() => expect(card).toHaveAttribute('data-selected', 'true'))
    expect(card).toHaveClass('td-card-flash')
    const expectCleared = () => {
      expect(screen.getByLabelText('Filter tasks')).toHaveValue('')
      expect(screen.getByLabelText('Show host')).toHaveValue('\u0000all')
      expect(screen.getByLabelText('Show label')).toHaveValue('\u0000all')
      expect(screen.getByLabelText('Group tasks by')).toHaveValue('host')
      expect(screen.getByLabelText('Show done')).toBeChecked()
    }
    expectCleared()
    fireEvent.click(screen.getByRole('button', { name: 'Workspaces' }))
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    expectCleared()
    expect(screen.getByTestId('task-card-local:codex:d1')).toBeInTheDocument()
  })

  it('does not notify a wait the dashboard on screen lists, and notifies one it does not', () => {
    vi.spyOn(document, 'hasFocus').mockReturnValue(true)
    mockUseTasks.mockReturnValue(tasksStateWith([paneTask('listed', 'nowhere')]))

    render(<App />)
    fireEvent.keyDown(window, { key: 's', shiftKey: true, ctrlKey: true, metaKey: true })
    expect(screen.getByTestId('task-card-listed')).toBeInTheDocument()

    emitTaskSnapshot([waitingTask('listed', 'nowhere', 'w1-l'), waitingTask('unlisted', 'main', 'w1-u')])

    expect(window.Notification).toHaveBeenCalledTimes(1)
    expect(window.Notification).toHaveBeenCalledWith('Agent waiting', expect.objectContaining({ tag: 'w1-u' }))
  })

  it('does not mark a pane again for a wait already cleared in this tab', () => {
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => {
      const ctx = useContext(LayoutActionsContext)
      return (
        <div data-pane-id={pane.id} data-attention={ctx?.hasPaneAttention(pane.id) ? 'true' : undefined}>
          <button onClick={() => ctx?.clearPaneAttention(pane.id)}>Clear {pane.id}</button>
        </div>
      )
    })

    const { unmount } = render(<App />)
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a'), waitingTask('b', 'side', 'w1-b')])
    fireEvent.click(screen.getByRole('button', { name: 'Clear main' }))
    expect(document.querySelector('[data-pane-id="main"]')).not.toHaveAttribute('data-attention')
    expect(document.querySelector('[data-pane-id="side"]')).toHaveAttribute('data-attention', 'true')

    unmount()
    taskEventsMock.state = { store: null, status: 'connecting' }
    render(<App />)
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a'), waitingTask('b', 'side', 'w1-b')])
    expect(document.querySelector('[data-pane-id="main"]')).not.toHaveAttribute('data-attention')
    expect(document.querySelector('[data-pane-id="side"]')).toHaveAttribute('data-attention', 'true')
  })

  it('clears a workspace\'s attention when the workspace is selected', () => {
    currentWorkspaces = { ...workspaces, active: 'ops' }
    render(<App />)
    emitTaskSnapshot([waitingTask('a', 'main', 'w1-a'), waitingTask('b', 'ops-main', 'w1-b')])
    expect(screen.getByRole('tab', { name: /^Dev\b/ })).toHaveAttribute('data-attention', 'true')

    fireEvent.click(screen.getByRole('tab', { name: /^Dev\b/ }))

    expect(screen.getByRole('tab', { name: /^Dev\b/ })).not.toHaveAttribute('data-attention')
  })
})

describe('App adding an SSH host from the pane settings dialog', () => {
  let addSSHConfigHost: ReturnType<typeof paneSettings.defaults>['addSSHConfigHost']

  beforeEach(() => {
    mockUseBrowserNotificationPermission.mockImplementation(() => {})
    mockUseSessionsOverview.mockReturnValue({})
    mockUseGitInfoSnapshotMap.mockReturnValue({})
    mockUseAgentBoardEnabled.mockReturnValue(false)

    addSSHConfigHost = vi.fn().mockResolvedValue('prod-web')
    paneSettings.value = {
      ...paneSettings.defaults(),
      isOpen: true,
      // An ssh pane is what makes the settings dialog show the connection
      // picker the "+ Add" button lives beside.
      currentPane: { id: 'main', type: 'ssh', connection: '' },
      addSSHConfigHost,
    }
  })

  afterEach(() => {
    paneSettings.value = paneSettings.defaults()
    mockUseBrowserNotificationPermission.mockReset()
    mockUseSessionsOverview.mockReset()
    mockUseGitInfoSnapshotMap.mockReset()
    mockUseAgentBoardEnabled.mockReset()
    vi.restoreAllMocks()
  })

  function fillHost() {
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'prod-web' } })
    fireEvent.change(screen.getByLabelText('Hostname'), { target: { value: 'prod.example.com' } })
    fireEvent.change(screen.getByLabelText('User'), { target: { value: 'ubuntu' } })
  }

  it('offers no add-host dialog until it is asked for', () => {
    render(<App />)

    expect(screen.queryByLabelText('Add SSH host')).toBeNull()
  })

  it('opens the add-host dialog from the connection picker', () => {
    render(<App />)

    fireEvent.click(screen.getByRole('button', { name: '+ Add' }))

    expect(screen.getByLabelText('Add SSH host')).toBeInTheDocument()
  })

  it('writes the host to the ssh config and closes the dialog', async () => {
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: '+ Add' }))

    fillHost()
    fireEvent.click(screen.getByRole('button', { name: 'Add' }))

    await waitFor(() => {
      expect(addSSHConfigHost).toHaveBeenCalledWith({
        name: 'prod-web',
        hostname: 'prod.example.com',
        user: 'ubuntu',
      })
    })
    await waitFor(() => {
      expect(screen.queryByLabelText('Add SSH host')).toBeNull()
    })
  })

  it('keeps the dialog open and shows why when the write fails', async () => {
    addSSHConfigHost.mockRejectedValue(new Error('~/.ssh/config is read-only'))
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: '+ Add' }))

    fillHost()
    fireEvent.click(screen.getByRole('button', { name: 'Add' }))

    expect(await screen.findByText('~/.ssh/config is read-only')).toBeInTheDocument()
    expect(screen.getByLabelText('Add SSH host')).toBeInTheDocument()
  })

  it('falls back to a generic message when the failure carries no message', async () => {
    addSSHConfigHost.mockRejectedValue('nope')
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: '+ Add' }))

    fillHost()
    fireEvent.click(screen.getByRole('button', { name: 'Add' }))

    expect(await screen.findByText('Failed to add host')).toBeInTheDocument()
  })

  it('marks the dialog as saving while the write is in flight, and stops when it settles', async () => {
    let finishWrite: (name: string) => void = () => {}
    addSSHConfigHost.mockReturnValue(new Promise<string>((resolve) => { finishWrite = resolve }))
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: '+ Add' }))

    fillHost()
    fireEvent.click(screen.getByRole('button', { name: 'Add' }))

    expect(await screen.findByRole('button', { name: 'Saving…' })).toBeDisabled()

    finishWrite('prod-web')

    await waitFor(() => {
      expect(screen.queryByLabelText('Add SSH host')).toBeNull()
    })
  })

  it('abandons the dialog without writing anything when it is cancelled', () => {
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: '+ Add' }))
    fillHost()

    // Both dialogs are on screen, and both have a Cancel; this is the add-host
    // one.
    fireEvent.click(within(screen.getByLabelText('Add SSH host')).getByRole('button', { name: 'Cancel' }))

    expect(addSSHConfigHost).not.toHaveBeenCalled()
    expect(screen.queryByLabelText('Add SSH host')).toBeNull()
  })

  // efficacy:exempt unchanged by the task dashboard branch — the red-check maps the blank line
  // before the describe block appended below this one onto this test.
  it('offers a host that is already configured as a connection for the pane', () => {
    // The other half of the flow: once the hook reports the refreshed list, the
    // name has to reach the picker the pane is actually configured from.
    paneSettings.value = { ...paneSettings.value, sshConnectionNames: ['prod-web', 'staging'] }
    render(<App />)

    const connectionPicker = Array.from(
      screen.getByLabelText('Pane settings').querySelectorAll('select'),
    ).find((select) => select.querySelector('option[value=""]')?.textContent === '— select connection —')

    expect(connectionPicker).toBeDefined()
    expect(Array.from(connectionPicker!.options).map((option) => option.textContent))
      .toEqual(['— select connection —', 'prod-web', 'staging'])
  })
})

describe('App task dashboard layer', () => {
  it('leaves an unsupported preference record untouched on mount until Group changes', () => {
    const key = 'panemux:task-dashboard-prefs'
    const raw = JSON.stringify({ version: 2, viewMode: 'future-view', groupMode: 'future-group', extra: 'keep' })
    window.localStorage.setItem(key, raw)
    render(<App />)
    expect(window.localStorage.getItem(key)).toBe(raw)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    expect(screen.getByLabelText('Group tasks by')).toHaveValue('none')
    expect(window.localStorage.getItem(key)).toBe(raw)
    fireEvent.change(screen.getByLabelText('Group tasks by'), { target: { value: 'repo' } })
    expect(JSON.parse(window.localStorage.getItem(key)!)).toEqual({
      version: 1, viewMode: 'cards', groupMode: 'repo', sort: { key: 'state', direction: 'asc' },
    })
  })

  it('keeps stored view mode and sort when Group changes, including returning to the loaded group', () => {
    const key = 'panemux:task-dashboard-prefs'
    const prefs = { version: 1, viewMode: 'table', groupMode: 'none', sort: { key: 'elapsed', direction: 'desc' } }
    window.localStorage.setItem(key, JSON.stringify(prefs))
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    for (const groupMode of ['repo', 'host', 'none']) {
      fireEvent.change(screen.getByLabelText('Group tasks by'), { target: { value: groupMode } })
      expect(JSON.parse(window.localStorage.getItem(key)!)).toEqual({ ...prefs, groupMode })
    }
  })

  it('restores Group, view and sort after reload while keeping search and Show done transient', () => {
    const first = render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    fireEvent.change(screen.getByLabelText('Group tasks by'), { target: { value: 'repo' } })
    fireEvent.change(screen.getByLabelText('Filter tasks'), { target: { value: 'temporary' } })
    fireEvent.click(screen.getByLabelText('Show done'))
    fireEvent.click(screen.getByRole('button', { name: 'Table' }))
    fireEvent.click(screen.getByRole('button', { name: /Sort by Elapsed/ }))
    first.unmount()
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    expect(screen.getByRole('button', { name: 'Table' })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByRole('columnheader', { name: /Elapsed/ })).toHaveAttribute('aria-sort', 'descending')
    expect(screen.getByLabelText('Group tasks by')).toHaveValue('repo')
    expect(screen.getByLabelText('Filter tasks')).toHaveValue('')
    expect(screen.getByLabelText('Show done')).not.toBeChecked()
    expect(screen.getByText('Group', { selector: 'label' })).toBeInTheDocument()
  })

  beforeEach(() => {
    currentWorkspaces = workspaces
    mockUseBrowserNotificationPermission.mockImplementation(() => {})
    mockUseSessionsOverview.mockReturnValue({})
    mockUseGitInfoSnapshotMap.mockReturnValue({})
    mockUseAgentBoardEnabled.mockReturnValue(false)
    mockCreatePane.mockClear()
    mockCreatePane.mockResolvedValue(undefined)
    mockSetActiveWorkspace.mockClear()
    mockSetActiveWorkspace.mockResolvedValue(undefined)
    mockTerminalPane.mockImplementation(({ pane }: { pane: { id: string } }) => <div data-pane-id={pane.id} />)
  })

  afterEach(() => {
    currentWorkspaces = workspaces
    vi.clearAllMocks()
  })

  const waitingTask = {
    id: 'local:claude:a',
    host: '',
    agent: 'claude',
    session_id: 'aaaa',
    cwd: '/workspace/user/panemux',
    state: 'wait',
    waiting_for: 'input needed',
    location: { kind: 'tmux', tmux_session: 'task-a', attachable: true },
  }

  it('applies availability frames to a stopped task\'s Resume state', () => {
    const stopped = {
      id: 'local:claude:stopped',
      host: '',
      agent: 'claude',
      session_id: 'aaaa',
      cwd: '/workspace/user/panemux',
      state: 'stop',
      location: { kind: 'none', attachable: false },
      actions: { resume: { status: 'unknown', reason: 'not_probed' }, summary: { status: 'available' } },
    }
    mockUseTasks.mockReturnValue(tasksStateWith([stopped]))
    render(<App />)
    emitTaskSnapshot([])
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    const resume = () => within(screen.getByTestId('task-card-local:claude:stopped')).getByRole('button', { name: /^Resume/ })
    expect(resume()).toBeEnabled()

    taskFrameSeq += 1
    emitTaskFrame({
      type: 'availability', epoch: 'e0', seq: taskFrameSeq, host: '',
      availability: [{ agent: 'claude', capability: 'resume', status: 'unavailable', reason: 'cli_missing' }],
    })
    expect(resume()).toBeDisabled()

    taskFrameSeq += 1
    emitTaskFrame({
      type: 'availability', epoch: 'e0', seq: taskFrameSeq, host: '',
      availability: [{ agent: 'claude', capability: 'resume', status: 'available' }],
    })
    expect(resume()).toBeEnabled()
  })

  it('starts on the workspaces and collects tasks only while the dashboard is shown', () => {
    render(<App />)

    expect(screen.queryByRole('region', { name: 'Task dashboard' })).not.toBeInTheDocument()
    expect(mockUseTasks).toHaveBeenLastCalledWith(false)

    fireEvent.click(screen.getByRole('button', { name: 'Tasks' }))
    expect(screen.getByRole('region', { name: 'Task dashboard' })).toBeInTheDocument()
    expect(mockUseTasks).toHaveBeenLastCalledWith(true)
    expect(screen.getByTestId('workspace-layer')).toHaveAttribute('inert')

    fireEvent.click(screen.getByRole('button', { name: 'Workspaces' }))
    expect(screen.queryByRole('region', { name: 'Task dashboard' })).not.toBeInTheDocument()
    expect(mockUseTasks).toHaveBeenLastCalledWith(false)
    expect(screen.getByTestId('workspace-layer')).not.toHaveAttribute('inert')
  })

  it('keeps all five board settings and their results across workspace round trips, including edits and clearing', () => {
    const tasks = [
      paneTask('remote-done', 'nowhere', 'stop', { host: 'dev-server', cwd: '/workspace/user/alpha', labels: ['feature'], done: true }),
      paneTask('local', 'nowhere', 'busy', { cwd: '/workspace/user/beta', labels: ['infra'] }),
      paneTask('other-label', 'nowhere', 'busy', { host: 'dev-server', cwd: '/workspace/user/alpha', labels: ['infra'] }),
      paneTask('other-query', 'nowhere', 'busy', { host: 'dev-server', cwd: '/workspace/user/gamma', labels: ['feature'] }),
    ]
    mockUseTasks.mockReturnValue(tasksStateWith(tasks))
    render(<App />)
    const open = () => fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    const roundTrip = () => {
      fireEvent.click(screen.getByRole('button', { name: 'Workspaces' }))
      expect(screen.queryByRole('region', { name: 'Task dashboard' })).not.toBeInTheDocument()
      fireEvent.click(screen.getByRole('tab', { name: /^Ops\b/ }))
      open()
    }
    const change = (name: string, value: string) => fireEvent.change(screen.getByLabelText(name), { target: { value } })
    const cards = () => screen.queryAllByTestId(/^task-card-/).map((card) => card.getAttribute('data-testid'))
    open()
    change('Filter tasks', 'alpha')
    change('Show host', 'dev-server')
    change('Show label', 'feature')
    change('Group tasks by', 'host')
    fireEvent.click(screen.getByLabelText('Show done'))
    roundTrip()
    expect(screen.getByLabelText('Filter tasks')).toHaveValue('alpha')
    expect(screen.getByLabelText('Show host')).toHaveValue('dev-server')
    expect(screen.getByLabelText('Show label')).toHaveValue('feature')
    expect(screen.getByLabelText('Group tasks by')).toHaveValue('host')
    expect(screen.getByLabelText('Show done')).toBeChecked()
    expect(screen.getByRole('region', { name: 'dev-server — Done' })).toBeInTheDocument()
    expect(cards()).toEqual(['task-card-remote-done'])

    change('Filter tasks', 'beta')
    change('Show host', '') // The local host must stay distinct from All.
    change('Show label', 'infra')
    change('Group tasks by', 'label')
    fireEvent.click(screen.getByLabelText('Show done'))
    roundTrip()
    expect(screen.getByLabelText('Filter tasks')).toHaveValue('beta')
    expect(screen.getByLabelText('Show host')).toHaveValue('')
    expect(screen.getByLabelText('Show label')).toHaveValue('infra')
    expect(screen.getByLabelText('Group tasks by')).toHaveValue('label')
    expect(screen.getByLabelText('Show done')).not.toBeChecked()
    expect(screen.queryByRole('region', { name: / — Done$/ })).not.toBeInTheDocument()
    expect(screen.getByRole('region', { name: 'infra — Working' })).toBeInTheDocument()
    expect(cards()).toEqual(['task-card-local'])

    change('Filter tasks', '')
    change('Show host', '\u0000all')
    change('Show label', '\u0000all')
    change('Group tasks by', 'none')
    roundTrip()
    expect(screen.getByLabelText('Filter tasks')).toHaveValue('')
    expect(screen.getByLabelText('Show host')).toHaveValue('\u0000all')
    expect(screen.getByLabelText('Show label')).toHaveValue('\u0000all')
    expect(screen.getByLabelText('Group tasks by')).toHaveValue('none')
    expect(screen.getByLabelText('Show done')).not.toBeChecked()
    expect(cards()).toHaveLength(3)
  })

  it.each(['loading', 'error', 'missing-host'] as const)(
    'keeps unavailable host and label choices through %s and workspace round trips', (condition) => {
      const local = paneTask('local', 'nowhere', 'busy', { labels: ['infra'] })
      const remote = paneTask('remote', 'nowhere', 'busy', { host: 'dev-server', labels: ['feature'] })
      const full = tasksStateWith([local, remote])
      mockUseTasks.mockReturnValue(full)
      const { rerender } = render(<App />)
      const open = () => fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
      const roundTrip = () => {
        fireEvent.click(screen.getByRole('button', { name: 'Workspaces' }))
        open()
      }
      open()
      fireEvent.change(screen.getByLabelText('Show host'), { target: { value: 'dev-server' } })
      fireEvent.change(screen.getByLabelText('Show label'), { target: { value: 'feature' } })
      const unavailable = condition === 'missing-host'
        ? { ...full, data: { hosts: [{ name: '', status: 'ok' }], tasks: [local] } }
        : { ...full, data: null, loading: condition === 'loading', error: condition === 'error' ? 'Collection failed' : null }
      mockUseTasks.mockReturnValue(unavailable)
      rerender(<App />)
      roundTrip()
      expect(screen.getByLabelText('Show host')).toHaveValue('\u0000all')
      expect(screen.getByLabelText('Show label')).toHaveValue('\u0000all')
      if (condition === 'missing-host') expect(screen.getByTestId('task-card-local')).toBeInTheDocument()
      mockUseTasks.mockReturnValue(full)
      rerender(<App />)
      roundTrip()
      expect(screen.getByLabelText('Show host')).toHaveValue('dev-server')
      expect(screen.getByLabelText('Show label')).toHaveValue('feature')
      expect(screen.getByTestId('task-card-remote')).toBeInTheDocument()
      expect(screen.queryByTestId('task-card-local')).not.toBeInTheDocument()
    },
  )

  it('switches layers with Cmd/Ctrl+Shift+S by default, even from inside a terminal', () => {
    render(<App />)
    const terminal = document.querySelector<HTMLElement>('[data-pane-id="main"]')!
    terminal.tabIndex = 0

    fireEvent.keyDown(terminal, { key: 'S', ctrlKey: true, shiftKey: true })
    expect(screen.getByRole('region', { name: 'Task dashboard' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Workspaces' })).toHaveAttribute('aria-keyshortcuts', 'Control+Shift+S')

    fireEvent.keyDown(window, { key: 's', metaKey: true, shiftKey: true })
    expect(screen.queryByRole('region', { name: 'Task dashboard' })).not.toBeInTheDocument()
  })

  it('uses the key configured in display.task_dashboard_shortcut', () => {
    currentDisplayConfig = { show_header: false, show_status_bar: false, task_dashboard_shortcut: 'J' }
    try {
      render(<App />)
      expect(screen.getByRole('button', { name: 'Tasks' })).toHaveAttribute('title', 'Task dashboard (Ctrl+Shift+J)')

      fireEvent.keyDown(window, { key: 'S', ctrlKey: true, shiftKey: true })
      expect(screen.queryByRole('region', { name: 'Task dashboard' })).not.toBeInTheDocument()

      fireEvent.keyDown(window, { key: 'J', ctrlKey: true, shiftKey: true })
      expect(screen.getByRole('region', { name: 'Task dashboard' })).toBeInTheDocument()
    } finally {
      currentDisplayConfig = { show_header: false, show_status_bar: false }
    }
  })

  it('opens one pane when confirm is pressed twice before the first one exists', async () => {
    let finish: () => void = () => {}
    mockCreatePane.mockImplementationOnce(() => new Promise<void>((resolve) => { finish = resolve }))
    mockUseTasks.mockReturnValue(tasksStateWith([waitingTask]))
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Open: panemux' }))
    const confirm = screen.getByRole('button', { name: 'Open here' })
    fireEvent.click(confirm)
    fireEvent.click(confirm)
    expect(mockCreatePane).toHaveBeenCalledTimes(1)
    await act(async () => finish())
  })

  it('opens from the detail panel through the same picker', async () => {
    mockUseTasks.mockReturnValue(tasksStateWith([waitingTask]))
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    fireEvent.click(screen.getByTestId(`task-card-${waitingTask.id}`))
    fireEvent.click(within(screen.getByRole('complementary', { name: 'Task details' })).getByRole('button', { name: 'Open: panemux' }))
    expect(mockCreatePane).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Open here' }))
    await waitFor(() => expect(mockCreatePane).toHaveBeenCalledWith(expect.anything(), expect.anything(), 'dev'))
  })

  const checkWorkspaceNaming = async (success: boolean) => {
    mockUseTasks.mockReturnValue(tasksStateWith([waitingTask]))
    if (success) mockCreateNamedWorkspace.mockResolvedValueOnce('new')
    else mockCreateNamedWorkspace.mockRejectedValueOnce(new Error('Naming failed'))
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Open: panemux' }))
    fireEvent.click(screen.getByRole('radio', { name: /New workspace/ }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Workspace name' }), { target: { value: 'Review' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create and open' }))
    if (success) {
      await waitFor(() => expect(mockCreatePane).toHaveBeenCalledWith(expect.anything(), expect.anything(), 'new'))
      expect(mockCreateNamedWorkspace.mock.invocationCallOrder.at(-1)).toBeLessThan(mockCreatePane.mock.invocationCallOrder.at(-1)!)
    } else {
      expect(await screen.findByRole('alert')).toHaveTextContent('Naming failed')
      expect(mockCreatePane).not.toHaveBeenCalled()
    }
  }
  it('creates and names the workspace before opening its pane', () => checkWorkspaceNaming(true))
  it('does not open a pane when naming the new workspace fails', () => checkWorkspaceNaming(false))


  const checkRetainedWorkspace = async (failure: 'naming' | 'pane') => {
    mockUseTasks.mockReturnValue(tasksStateWith([waitingTask]))
    mockCreateNamedWorkspace.mockImplementationOnce(async (_name, onCreated) => {
      currentWorkspaces = { ...workspaces, items: [...workspaces.items, { id: 'new', title: failure === 'naming' ? 'Workspace 3' : 'Review', layout: devLayout }] }
      onCreated('new')
      if (failure === 'naming') throw new Error('Naming failed')
      return 'new'
    })
    if (failure === 'pane') mockCreatePane.mockRejectedValueOnce(new Error('Pane failed'))
    const { rerender } = render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Open: panemux' }))
    fireEvent.click(screen.getByRole('radio', { name: /New workspace/ }))
    fireEvent.change(screen.getByRole('textbox', { name: 'Workspace name' }), { target: { value: 'Review' } })
    const callsBefore = mockCreateNamedWorkspace.mock.calls.length
    fireEvent.click(screen.getByRole('button', { name: 'Create and open' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(failure === 'naming' ? 'Naming failed' : 'Pane failed')
    if (failure === 'naming') expect(mockCreatePane).not.toHaveBeenCalled()
    rerender(<App />)
    expect(screen.getByRole('radio', { name: failure === 'naming' ? 'Workspace 3' : 'Review' })).toBeChecked()
    fireEvent.click(screen.getByRole('button', { name: 'Open here' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Open in workspace' })).toBeNull())
    expect(mockCreateNamedWorkspace).toHaveBeenCalledTimes(callsBefore + 1)
    expect(mockCreatePane).toHaveBeenLastCalledWith(expect.anything(), expect.anything(), 'new')
  }
  it('reuses the created workspace after naming fails', () => checkRetainedWorkspace('naming'))
  it('reuses the created workspace after pane creation fails', () => checkRetainedWorkspace('pane'))


  it('cancels task opening without creating a pane or leaving the dashboard', () => {
    mockUseTasks.mockReturnValue(tasksStateWith([waitingTask]))
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Open: panemux' }))
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(mockCreatePane).not.toHaveBeenCalled()
    expect(screen.getByRole('region', { name: 'Task dashboard' })).toBeInTheDocument()
  })

  it('keeps the panes mounted while the dashboard is shown', () => {
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: 'Tasks' }))
    expect(document.querySelector('[data-pane-id="main"]')).not.toBeNull()
  })

  it('counts waiting tasks on the back button', () => {
    mockUseTasks.mockReturnValue(tasksStateWith([waitingTask, { ...waitingTask, id: 'b', state: 'busy' }]))
    render(<App />)
    expect(screen.getByRole('button', { name: 'Tasks, 1 waiting for input when last checked' }))
      .toHaveTextContent('← Tasks1')
  })

  it('opens a task in a new tmux pane attached to its session', async () => {
    mockUseTasks.mockReturnValue(tasksStateWith([waitingTask]))
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))

    fireEvent.click(screen.getByRole('button', { name: 'Open: panemux' }))
    fireEvent.click(screen.getByRole('radio', { name: 'Ops' }))
    fireEvent.click(screen.getByRole('button', { name: 'Open here' }))

    await waitFor(() => expect(mockCreatePane).toHaveBeenCalledTimes(1))
    const [pane, placement] = mockCreatePane.mock.calls[0]
    expect(pane).toEqual(expect.objectContaining({ type: 'tmux', tmux_session: 'task-a', title: 'task-a' }))
    expect(mockCreatePane.mock.calls[0][2]).toBe('ops')
    expect(placement).toEqual({ type: 'workspace-edge', edge: 'right' })
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Task dashboard' })).not.toBeInTheDocument())
  })

  it('opens a remote task in an ssh_tmux pane on its connection', async () => {
    mockUseTasks.mockReturnValue(tasksStateWith([{ ...waitingTask, host: 'dev-server' }]))
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Open: panemux' }))
    fireEvent.click(screen.getByRole('radio', { name: 'Ops' }))
    fireEvent.click(screen.getByRole('button', { name: 'Open here' }))

    await waitFor(() => expect(mockCreatePane).toHaveBeenCalledTimes(1))
    expect(mockCreatePane.mock.calls[0][0]).toEqual(
      expect.objectContaining({ type: 'ssh_tmux', connection: 'dev-server', tmux_session: 'task-a' }),
    )
  })

  it('opens a host in a new ssh pane from its connection menu', async () => {
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Open a terminal on dev-server' }))
    fireEvent.click(screen.getByRole('button', { name: 'Open: dev-server' }))
    fireEvent.click(screen.getByRole('button', { name: 'Open here' }))

    await waitFor(() => expect(mockCreatePane).toHaveBeenCalledTimes(1))
    const [pane, placement] = mockCreatePane.mock.calls[0]
    expect(pane).toEqual(expect.objectContaining({ type: 'ssh', connection: 'dev-server', title: 'dev-server' }))
    expect(pane).not.toHaveProperty('tmux_session')
    expect(placement).toEqual({ type: 'workspace-edge', edge: 'right' })
    expect(screen.queryByRole('region', { name: 'Task dashboard' })).not.toBeInTheDocument()
  })

  it('opens a host in an ssh_tmux pane on the session the server named, every time anew', async () => {
    const hostSessionName = vi.fn().mockResolvedValue({ ok: true, launched: { tmux_session: 'dev-server-1a2b3c4d' } })
    mockUseTasks.mockReturnValue({ ...tasksStateWith([]), hostSessionName })
    render(<App />)
    for (let i = 0; i < 2; i++) {
      fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
      fireEvent.click(screen.getByRole('button', { name: 'Open a terminal on dev-server' }))
      fireEvent.click(screen.getByRole('radio', { name: /ssh_tmux/ }))
      const open = screen.getByRole('button', { name: 'Open: dev-server' })
      await waitFor(() => expect(open).toBeEnabled())
      fireEvent.click(open)
      fireEvent.click(screen.getByRole('button', { name: 'Open here' }))
      await waitFor(() => expect(mockCreatePane).toHaveBeenCalledTimes(i + 1))
    }
    for (const [pane] of mockCreatePane.mock.calls) {
      expect(pane).toEqual(expect.objectContaining({
        type: 'ssh_tmux', connection: 'dev-server', tmux_session: 'dev-server-1a2b3c4d',
      }))
    }
    expect(mockCreatePane.mock.calls[0][0].id).not.toBe(mockCreatePane.mock.calls[1][0].id)
  })

  it('reports a pane that could not be created', async () => {
    mockUseTasks.mockReturnValue(tasksStateWith([waitingTask]))
    mockCreatePane.mockRejectedValueOnce(new Error('HTTP 500'))
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Open: panemux' }))
    fireEvent.click(screen.getByRole('radio', { name: 'Ops' }))
    fireEvent.click(screen.getByRole('button', { name: 'Open here' }))

    expect(await screen.findByRole('alert')).toBeInTheDocument()
  })

  //efficacy:exempt Go to pane must preserve direct navigation without a picker; that behavior predates this PR.
  it('goes to the workspace of a pane already attached to the task', async () => {
    currentWorkspaces = {
      ...workspaces,
      items: [
        workspaces.items[0],
        {
          id: 'ops',
          title: 'Ops',
          layout: {
            direction: 'vertical',
            children: [{ size: 100, pane: { id: 'ops-tmux', type: 'tmux', tmux_session: 'task-a', title: 'agent' } }],
          },
        },
      ],
    }
    mockUseTasks.mockReturnValue(tasksStateWith([waitingTask]))
    render(<App />)
    fireEvent.click(screen.getByRole('button', { name: /^Tasks/ }))

    fireEvent.click(screen.getByRole('button', { name: 'Go to pane: panemux' }))

    expect(mockSetActiveWorkspace).toHaveBeenCalledWith('ops')
    expect(mockCreatePane).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog', { name: 'Open in workspace' })).toBeNull()
    expect(screen.queryByRole('region', { name: 'Task dashboard' })).not.toBeInTheDocument()
  })
})
