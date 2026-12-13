import React, { useEffect, useState } from 'react'
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TaskDashboard as ControlledTaskDashboard, INITIAL_TASK_DASHBOARD_VIEW_STATE, type TaskDashboardProps } from './TaskDashboard'
import type { TasksState, TaskActionResult } from '../hooks/useTasks'
import type { SSHConnectionsState } from '../hooks/useSSHConnections'
import type { Task, TaskAttach, TasksResponse, Workspace } from '../schemas'
import type { TaskTerminalStatus } from './TaskTerminal'
import { localhostFrameDocument } from '../utils/preview'

// Keep view settings in a parent, as App does, including across rerenders.
function TaskDashboard(props: Omit<TaskDashboardProps, 'viewState' | 'onViewStateChange'>) {
  const [viewState, setViewState] = useState(INITIAL_TASK_DASHBOARD_VIEW_STATE)
  return <ControlledTaskDashboard {...props} viewState={viewState} onViewStateChange={setViewState} />
}

// Issue #284: the dashboard's Type in pane popup. The terminal itself is
// TaskTerminal's (tested on its own); here it is a stub whose status the test
// drives, and whose mounts are counted so a resize or a poll that remounted it
// — a new WebSocket, a lost input target — would show.
const { terminals } = vi.hoisted(() => ({
  terminals: {
    mounts: [] as string[],
    onStatus: null as ((status: TaskTerminalStatus) => void) | null,
    onPreviewPath: undefined as ((path: string) => void) | undefined,
    onLinkActivate: undefined as ((url: string) => void) | undefined,
    onBrowserOpenRequest: undefined as ((url: string, source?: 'program' | 'link') => void) | undefined,
  },
}))

vi.mock('./TaskTerminal', () => ({
  TaskTerminal: ({ sessionId, onStatus, onPreviewPath, onLinkActivate, onBrowserOpenRequest }: {
    sessionId: string
    onStatus: (status: TaskTerminalStatus) => void
    onPreviewPath?: (path: string) => void
    onLinkActivate?: (url: string) => void
    onBrowserOpenRequest?: (url: string, source?: 'program' | 'link') => void
  }) => {
    terminals.onStatus = onStatus
    terminals.onPreviewPath = onPreviewPath
    terminals.onLinkActivate = onLinkActivate
    terminals.onBrowserOpenRequest = onBrowserOpenRequest
    useEffect(() => {
      terminals.mounts.push(sessionId)
    }, [sessionId])
    return (
      <div data-testid="task-terminal" data-session={sessionId}>
        <textarea className="xterm-helper-textarea" aria-label="Terminal input" />
      </div>
    )
  },
}))

const NOW = Date.parse('2026-09-25T12:00:00Z')

function task(overrides: Partial<Task>): Task {
  return {
    id: 'local:claude:a',
    host: '',
    agent: 'claude',
    session_id: 'aaaaaaaa-0000',
    cwd: '/workspace/user/panemux',
    state: 'wait',
    status_since: '2026-09-25T11:57:00Z',
    location: { kind: 'tmux', tmux_session: 'task-a', attachable: true },
    ...overrides,
  }
}

const waiting = task({ id: 'wait-1', state: 'wait', waiting_for: 'approve go test', cwd: '/workspace/user/review-api',
  location: { kind: 'tmux', tmux_session: 'review-api', attachable: true } })
const idle = task({ id: 'idle-1', state: 'idle', host: 'dev-server', cwd: '/remote/home/demo/docs',
  location: { kind: 'tmux', tmux_session: 'docs', attachable: true } })
const busy = task({ id: 'busy-1', state: 'busy', cwd: '/workspace/user/search',
  location: { kind: 'tmux', tmux_session: 'search', attachable: true } })
const outside = task({ id: 'idle-out', state: 'idle', cwd: '/workspace/user/notes', location: { kind: 'outside', attachable: false } })
const daemon = task({ id: 'wait-daemon', state: 'wait', agent: 'codex', cwd: '/workspace/user/codex',
  location: { kind: 'daemon', attachable: false } })
const withPane = task({ id: 'wait-pane', state: 'wait', cwd: '/workspace/user/infra',
  location: { kind: 'tmux', tmux_session: 'infra', attachable: true } })

function response(tasks: Task[]): TasksResponse {
  return { hosts: [{ name: '', status: 'ok' }, { name: 'dev-server', status: 'ok' }], tasks }
}

const ALL = [waiting, idle, busy, outside, daemon, withPane]

const workspaces: Workspace[] = [
  {
    id: 'main',
    title: 'Main',
    layout: {
      direction: 'horizontal',
      children: [{ size: 100, pane: { id: 'p-infra', type: 'tmux', tmux_session: 'infra', title: 'infra' } }],
    },
  },
]

function hostsState(): SSHConnectionsState {
  return {
    connections: [],
    sshConfigNames: [],
    loading: false,
    error: null,
    load: vi.fn().mockResolvedValue(undefined),
    create: vi.fn().mockResolvedValue(null),
    update: vi.fn().mockResolvedValue(null),
    remove: vi.fn().mockResolvedValue(null),
  }
}

type AttachResult = TaskActionResult<TaskAttach>

function deferred() {
  let resolve!: (value: AttachResult) => void
  const promise = new Promise<AttachResult>((r) => { resolve = r })
  return { promise, resolve }
}

function attached(sessionId: string, tmux = 'review-api'): AttachResult {
  return { ok: true, launched: { session_id: sessionId, tmux_session: tmux } }
}

function tasksState(overrides: Partial<TasksState> = {}, tasks: Task[] = ALL): TasksState {
  return {
    data: response(tasks),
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
    attach: vi.fn().mockResolvedValue(attached('board-0000000000000001')),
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

function view(state: TasksState, onOpenTask = vi.fn(), shown: Workspace[] = workspaces) {
  return (
    <TaskDashboard
      tasksState={state}
      hostsState={hostsState()}
      workspaces={shown}
      onOpenTask={onOpenTask}
      onShowWorkspaces={vi.fn()}
      now={() => NOW}
    />
  )
}

function renderDashboard(state: TasksState = tasksState(), onOpenTask = vi.fn()) {
  const utils = render(view(state, onOpenTask))
  return { ...utils, state, onOpenTask, rerenderWith: (next: TasksState) => utils.rerender(view(next, onOpenTask)) }
}

const card = (id: string) => screen.getByTestId(`task-card-${id}`)
const typeIn = (id: string) => within(card(id)).getByRole('button', { name: /^Type in pane: / })
const dialog = () => screen.getByRole('dialog')
const chip = () => within(dialog()).getByTestId('task-input-status')

async function openPopup(id = 'wait-1') {
  await act(async () => {
    fireEvent.click(typeIn(id))
  })
}

function setStatus(status: TaskTerminalStatus) {
  act(() => terminals.onStatus?.(status))
}

function key(target: Element | Window, init: KeyboardEventInit) {
  const event = new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init })
  act(() => {
    target.dispatchEvent(event)
  })
  return event
}

function pageTransition(type: 'pagehide' | 'pageshow', persisted: boolean) {
  const event = new Event(type)
  Object.defineProperty(event, 'persisted', { value: persisted })
  return event
}

function setNarrow(narrow: boolean) {
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string) => ({
      matches: narrow,
      media: query,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }),
  })
}

beforeEach(() => {
  terminals.mounts = []
  terminals.onStatus = null
  terminals.onPreviewPath = undefined
  window.localStorage.clear()
  setNarrow(false)
})

afterEach(() => {
  window.localStorage.clear()
})

// Issue #404: a task waiting on a codex permission request can be marked
// answered from the popup, between its header and the terminal.
describe('TaskDashboard Type in pane: codex permission wait', () => {
  const permission = task({ id: 'perm-1', agent: 'codex', state: 'wait', waiting_for: 'a permission request from codex',
    wait_signature: 'w1-perm', cwd: '/workspace/user/approve', location: { kind: 'tmux', tmux_session: 'approve', attachable: true } })

  it('offers Input given for the task, between the header and the terminal', async () => {
    const state = tasksState({}, [permission, waiting])
    renderDashboard(state)
    await openPopup('perm-1')

    const notice = within(dialog()).getByRole('status', { name: 'Codex permission request' })
    expect(notice).toHaveTextContent('Waiting for input: a permission request from codex')
    expect(within(dialog()).getByTestId('task-input-header').compareDocumentPosition(notice) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(notice.compareDocumentPosition(within(dialog()).getByTestId('task-terminal')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    await act(async () => {
      fireEvent.click(within(notice).getByRole('button', { name: 'Input given' }))
    })
    expect(state.inputGiven).toHaveBeenCalledWith(expect.objectContaining({ id: 'perm-1', wait_signature: 'w1-perm' }))
  })

  it('drops the failure of one wait when the next starts', async () => {
    const state = tasksState({ inputGiven: vi.fn().mockResolvedValue('boom') }, [permission, waiting])
    const { rerenderWith } = renderDashboard(state)
    await openPopup('perm-1')
    await act(async () => {
      fireEvent.click(within(dialog()).getByRole('button', { name: 'Input given' }))
    })
    expect(within(dialog()).getByRole('alert')).toHaveTextContent('Could not mark the input given: boom')

    rerenderWith({ ...state, data: response([{ ...permission, wait_signature: 'w1-perm-2' }, waiting]) })
    expect(within(dialog()).queryByRole('alert')).not.toBeInTheDocument()
  })

  it('gives the terminal the keys back once the input is given', async () => {
    renderDashboard(tasksState({}, [permission, waiting]))
    await openPopup('perm-1')
    const button = within(dialog()).getByRole('button', { name: 'Input given' })
    button.focus()

    await act(async () => {
      fireEvent.click(button)
    })
    expect(document.activeElement).toBe(within(dialog()).getByRole('textbox', { name: 'Terminal input' }))
  })

  //efficacy:exempt the strip's absence is what the branch keeps from main, so it passes without the branch too
  it('shows nothing for a task waiting on anything else', async () => {
    renderDashboard()
    await openPopup('wait-1')
    expect(within(dialog()).queryByRole('status', { name: 'Codex permission request' })).not.toBeInTheDocument()
  })
})

// Issue #386: the popup opens a localhost URL as a pane does — a clicked link
// beside the terminal, a request or an OSC 8 link after Preview — and no
// forward is asked for its attach.
describe('TaskDashboard Type in pane: localhost preview', () => {
  let open: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response('{}'))
    open = vi.spyOn(window, 'open').mockReturnValue(null)
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('previews a clicked localhost link beside the terminal', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')

    act(() => terminals.onLinkActivate!('http://localhost:5173/'))

    const frame = within(dialog()).getByTitle('Preview of http://localhost:5173/')
    expect(frame).toHaveAttribute('srcdoc', localhostFrameDocument('http://localhost:5173/'))
    expect(open).not.toHaveBeenCalled()
    expect(globalThis.fetch).not.toHaveBeenCalledWith(expect.stringContaining('/open-url'), expect.anything())
  })

  it('asks before opening a requested localhost URL, with Preview, Open and Ignore', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')

    act(() => terminals.onBrowserOpenRequest!('http://localhost:5173/'))
    expect(within(dialog()).getByText('http://localhost:5173/')).toBeInTheDocument()
    expect(within(dialog()).getByRole('button', { name: 'Ignore' })).toBeInTheDocument()
    fireEvent.click(within(dialog()).getByRole('button', { name: 'Open' }))

    expect(open).toHaveBeenCalledWith('http://localhost:5173/', '_blank', 'noopener,noreferrer')
    expect(globalThis.fetch).not.toHaveBeenCalled()
    expect(within(dialog()).queryByRole('button', { name: 'Ignore' })).toBeNull()

    act(() => terminals.onBrowserOpenRequest!('http://localhost:5173/', 'link'))
    fireEvent.click(within(dialog()).getByRole('button', { name: 'Preview' }))
    expect(within(dialog()).getByTitle('Preview of http://localhost:5173/')).toBeInTheDocument()
  })

  it('previews a localhost link of a task on an SSH host through its relay (issue #387)', async () => {
    vi.mocked(globalThis.fetch).mockImplementation(async () => new Response(JSON.stringify({
      status: 'ready', kind: 'url', url: 'http://127.0.0.1:49152/', path: 'http://localhost:5173/', host: 'dev-server',
    })))
    renderDashboard()
    await openPopup('idle-1')
    setStatus('connected')

    await act(async () => {
      terminals.onLinkActivate!('http://localhost:5173/')
    })
    const frame = within(dialog()).getByTitle('Preview of http://localhost:5173/')
    expect(frame).toHaveAttribute('srcdoc', localhostFrameDocument('http://127.0.0.1:49152/'))
    expect(within(dialog()).getByRole('region', { name: 'Preview' })).toHaveTextContent('dev-server')
    expect(globalThis.fetch).toHaveBeenCalledWith(expect.stringMatching(/^\/api\/sessions\/board-.*\/preview$/),
      expect.objectContaining({ body: JSON.stringify({ url: 'http://localhost:5173/' }) }))
    expect(open).not.toHaveBeenCalled()

    // A program's request offers Preview there too.
    act(() => terminals.onBrowserOpenRequest!('http://localhost:5174/'))
    expect(within(dialog()).getByRole('button', { name: 'Preview' })).toBeInTheDocument()
  })

  // Not connected, the preview cannot open, so it is not offered; a request
  // raised by the attach that ended is gone once Reconnect replaces it.
  it('offers no Preview while disconnected, and drops a request when the attach is replaced', async () => {
    const state = tasksState({
      attach: vi.fn()
        .mockResolvedValueOnce(attached('board-0000000000000001'))
        .mockResolvedValueOnce(attached('board-0000000000000001')),
    })
    renderDashboard(state)
    await openPopup()
    setStatus('connected')

    act(() => terminals.onBrowserOpenRequest!('http://localhost:5173/'))
    expect(within(dialog()).getByRole('button', { name: 'Preview' })).toBeInTheDocument()
    setStatus('disconnected')
    expect(within(dialog()).queryByRole('button', { name: 'Preview' })).toBeNull()
    expect(within(dialog()).getByRole('button', { name: 'Ignore' })).toBeInTheDocument()

    await act(async () => {
      fireEvent.click(within(dialog()).getByRole('button', { name: 'Reconnect' }))
    })
    setStatus('connected')
    expect(within(dialog()).queryByRole('button', { name: 'Ignore' })).toBeNull()
  })

  // The strip asks about another URL while a preview is open: it stays over
  // the terminal, so the preview's header and its controls stay in view.
  it('keeps the approval strip on the terminal side while a preview is open', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')
    act(() => terminals.onLinkActivate!('http://localhost:5173/first'))

    act(() => terminals.onBrowserOpenRequest!('http://localhost:5173/second'))

    const strip = dialog().querySelector('[data-pane-url-request="true"]') as HTMLElement
    expect(strip).not.toBeNull()
    expect(strip.closest('.pm-preview-terminal')).not.toBeNull()
    expect(strip.closest('.pm-preview')).toBeNull()
  })
})

describe('TaskDashboard Type in pane: entry', () => {
  it('offers Type in pane on waiting and idle cards that can be attached, and on the detail panel', () => {
    renderDashboard()
    expect(typeIn('wait-1')).toHaveTextContent('Type in pane')
    expect(typeIn('idle-1')).toBeInTheDocument()
    expect(within(card('busy-1')).queryByRole('button', { name: /^Type in pane: / })).toBeNull()

    fireEvent.click(within(card('wait-1')).getByRole('button', { name: 'review-api' }))
    const detail = screen.getByRole('complementary', { name: 'Task details' })
    expect(within(detail).getByRole('button', { name: /^Type in pane: / })).toBeInTheDocument()
    // The existing way to the workspace stays a button of its own.
    expect(within(detail).getByRole('button', { name: /^Open: / })).toBeInTheDocument()
  })

  it('shows why a waiting or idle task cannot be typed into, instead of the button', () => {
    renderDashboard()
    expect(within(card('idle-out')).queryByRole('button', { name: /^Type in pane: / })).toBeNull()
    expect(within(card('wait-daemon')).queryByRole('button', { name: /^Type in pane: / })).toBeNull()

    fireEvent.click(within(card('wait-daemon')).getByRole('button', { name: 'codex' }))
    const detail = screen.getByRole('complementary', { name: 'Task details' })
    expect(detail).toHaveTextContent("Type in pane is not available: run by codex's shared daemon")
  })
})

describe('TaskDashboard Type in pane: opening', () => {
  it('opens one attach per press: the button shows Connecting… and is disabled until it settles', async () => {
    const pending = deferred()
    const state = tasksState({ attach: vi.fn().mockReturnValue(pending.promise) })
    renderDashboard(state)

    await openPopup()
    expect(state.attach).toHaveBeenCalledTimes(1)
    expect(state.attach).toHaveBeenCalledWith(waiting)
    const button = within(card('wait-1')).getByRole('button', { name: /^Type in pane: / })
    expect(button).toHaveTextContent('Connecting…')
    expect(button).toBeDisabled()
    fireEvent.click(button)
    expect(state.attach).toHaveBeenCalledTimes(1)

    expect(dialog()).toHaveAccessibleName('Type in pane: review-api')
    expect(chip()).toHaveTextContent('Connecting')
    expect(screen.queryByTestId('task-terminal')).toBeNull()

    await act(async () => pending.resolve(attached('board-0000000000000001')))
    expect(screen.getByTestId('task-terminal')).toHaveAttribute('data-session', 'board-0000000000000001')
    setStatus('connecting')
    expect(chip()).toHaveTextContent('Connecting')
    setStatus('connected')
    expect(chip()).toHaveTextContent('Connected')
  })

  it('shows the task, its state, host, agent and the tmux session input goes to', async () => {
    renderDashboard(tasksState({ attach: vi.fn().mockResolvedValue(attached('board-0000000000000001', 'docs')) }))
    await openPopup('idle-1')
    const header = within(dialog()).getByTestId('task-input-header')
    expect(header).toHaveTextContent('docs')
    expect(header).toHaveTextContent('Idle')
    expect(header).toHaveTextContent('dev-server · claude · tmux: docs')
  })

  it('discards an attach that answers after the popup was closed and another task opened', async () => {
    const first = deferred()
    const second = deferred()
    const state = tasksState({ attach: vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise) })
    renderDashboard(state)

    await openPopup('wait-1')
    fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' }))
    await openPopup('idle-1')

    await act(async () => first.resolve(attached('board-000000000000000a')))
    expect(screen.queryByTestId('task-terminal')).toBeNull()
    expect(state.detach).toHaveBeenCalledWith('board-000000000000000a')
    expect(dialog()).toHaveAccessibleName('Type in pane: docs')

    await act(async () => second.resolve(attached('board-000000000000000b', 'docs')))
    expect(screen.getByTestId('task-terminal')).toHaveAttribute('data-session', 'board-000000000000000b')
    expect(state.detach).not.toHaveBeenCalledWith('board-000000000000000b')
  })

  it('keeps the attach a reopened popup for the same task shares with the closed one', async () => {
    const first = deferred()
    const second = deferred()
    const state = tasksState({ attach: vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise) })
    renderDashboard(state)

    await openPopup('wait-1')
    fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' }))
    await openPopup('wait-1')

    // The server answers both requests with the same attach.
    await act(async () => first.resolve(attached('board-00000000000000aa')))
    expect(state.detach).not.toHaveBeenCalled()
    await act(async () => second.resolve(attached('board-00000000000000aa')))
    expect(screen.getByTestId('task-terminal')).toHaveAttribute('data-session', 'board-00000000000000aa')
    expect(state.detach).not.toHaveBeenCalled()
  })

  it('ends a shared attach when the reopened popup closes before either answer', async () => {
    const first = deferred()
    const second = deferred()
    const state = tasksState({ attach: vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise) })
    renderDashboard(state)

    await openPopup('wait-1')
    fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' }))
    await openPopup('wait-1')
    await act(async () => first.resolve(attached('board-00000000000000aa')))
    fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' }))
    await act(async () => second.resolve(attached('board-00000000000000aa')))

    expect(screen.queryByRole('dialog')).toBeNull()
    expect(state.detach).toHaveBeenCalledWith('board-00000000000000aa')
  })
})

describe('TaskDashboard Type in pane: closing', () => {
  it('ends only the attach, keeps the selection and filter, and returns focus to the button it was opened from', async () => {
    const { state } = renderDashboard()
    fireEvent.click(within(card('wait-1')).getByRole('button', { name: 'review-api' }))
    fireEvent.change(screen.getByRole('searchbox', { name: 'Filter tasks' }), { target: { value: 'workspace' } })

    await openPopup()
    setStatus('connected')
    fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' }))

    expect(screen.queryByRole('dialog')).toBeNull()
    expect(state.detach).toHaveBeenCalledWith('board-0000000000000001')
    expect(screen.getByRole('searchbox', { name: 'Filter tasks' })).toHaveValue('workspace')
    expect(within(card('wait-1')).getByRole('button', { name: 'review-api' })).toHaveAttribute('aria-pressed', 'true')
    expect(document.activeElement).toBe(typeIn('wait-1'))
  })

  it('returns focus to the detail panel button when opened from there', async () => {
    renderDashboard()
    fireEvent.click(within(card('wait-1')).getByRole('button', { name: 'review-api' }))
    const detail = screen.getByRole('complementary', { name: 'Task details' })
    await act(async () => {
      fireEvent.click(within(detail).getByRole('button', { name: /^Type in pane: / }))
    })
    fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' }))
    expect(document.activeElement).toBe(within(detail).getByRole('button', { name: /^Type in pane: / }))
  })

  it('ends the attach when the dashboard goes away with the popup open', async () => {
    const { state, unmount } = renderDashboard()
    await openPopup()
    unmount()
    expect(state.detach).toHaveBeenCalledWith('board-0000000000000001')
  })

  it('asks for the attach again when the page comes back from the back/forward cache while connecting', async () => {
    const first = deferred()
    const state = tasksState({
      attach: vi.fn().mockReturnValueOnce(first.promise).mockResolvedValueOnce(attached('board-00000000000000bb')),
    })
    renderDashboard(state)
    await openPopup()
    act(() => {
      window.dispatchEvent(pageTransition('pagehide', true))
    })
    await act(async () => first.resolve(attached('board-00000000000000aa')))
    expect(state.detach).toHaveBeenCalledWith('board-00000000000000aa')

    await act(async () => {
      window.dispatchEvent(pageTransition('pageshow', true))
    })
    expect(state.attach).toHaveBeenCalledTimes(2)
    expect(screen.getByTestId('task-terminal')).toHaveAttribute('data-session', 'board-00000000000000bb')
  })

  it('asks for the attach again when a connected popup comes back from the back/forward cache', async () => {
    const state = tasksState({
      attach: vi.fn()
        .mockResolvedValueOnce(attached('board-0000000000000001'))
        .mockResolvedValueOnce(attached('board-0000000000000002')),
    })
    renderDashboard(state)
    await openPopup()
    setStatus('connected')
    act(() => {
      window.dispatchEvent(pageTransition('pagehide', true))
    })
    expect(state.detach).toHaveBeenCalledWith('board-0000000000000001')

    await act(async () => {
      window.dispatchEvent(pageTransition('pageshow', true))
    })
    expect(state.attach).toHaveBeenCalledTimes(2)
    expect(screen.getByTestId('task-terminal')).toHaveAttribute('data-session', 'board-0000000000000002')
  })

  it('does not ask again on a first page load', async () => {
    const state = tasksState()
    renderDashboard(state)
    await openPopup()
    await act(async () => {
      window.dispatchEvent(pageTransition('pageshow', false))
    })
    expect(state.attach).toHaveBeenCalledTimes(1)
  })

  it('ends the attach when the page is left with the popup open', async () => {
    const { state } = renderDashboard()
    await openPopup()
    act(() => {
      window.dispatchEvent(new Event('pagehide'))
    })
    expect(state.detach).toHaveBeenCalledWith('board-0000000000000001')
  })
})

describe('TaskDashboard Type in pane: keyboard', () => {
  it('sends Escape to the terminal while it has focus', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')
    const input = screen.getByLabelText('Terminal input')
    input.focus()
    const event = key(input, { key: 'Escape' })
    expect(event.defaultPrevented).toBe(false)
    expect(screen.getByRole('dialog')).toBeInTheDocument()
  })

  it('closes on Escape when focus is in the header', async () => {
    const { state } = renderDashboard()
    await openPopup()
    const close = within(dialog()).getByRole('button', { name: 'Close' })
    close.focus()
    key(close, { key: 'Escape' })
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(state.detach).toHaveBeenCalled()
  })

  it('does not close on Escape while focus is on the popup itself or below the header', async () => {
    renderDashboard(tasksState({ attach: vi.fn().mockResolvedValue({ ok: false, error: 'the tmux session has ended' }) }))
    await openPopup()
    // Focus starts on the popup itself, before any terminal can take it.
    expect(document.activeElement).toBe(dialog())
    key(dialog(), { key: 'Escape' })
    expect(screen.getByRole('dialog')).toBeInTheDocument()

    const retry = within(dialog()).getByRole('button', { name: 'Retry' })
    retry.focus()
    key(retry, { key: 'Escape' })
    expect(screen.getByRole('dialog')).toBeInTheDocument()
  })

  it('does not close on Escape after a disconnect moves focus to the popup', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')
    screen.getByLabelText('Terminal input').focus()
    setStatus('disconnected')
    // A browser drops focus from the now inert terminal and the popup takes
    // it; jsdom does not, so put it where the browser would.
    dialog().focus()
    key(dialog(), { key: 'Escape' })
    expect(screen.getByRole('dialog')).toBeInTheDocument()
  })

  it('closes on Cmd/Ctrl+Shift+Escape even from the terminal, without sending it there', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')
    const input = screen.getByLabelText('Terminal input')
    input.focus()
    const reached = vi.fn()
    input.addEventListener('keydown', reached)
    key(input, { key: 'Escape', ctrlKey: true, shiftKey: true })
    expect(reached).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('keeps Tab inside the popup from the header, and leaves Tab to the terminal', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')
    const buttons = within(dialog()).getAllByRole('button')
    const first = buttons[0]
    first.focus()
    const back = key(first, { key: 'Tab', shiftKey: true })
    expect(back.defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(screen.getByLabelText('Terminal input'))

    const outside = document.body
    ;(document.activeElement as HTMLElement).blur()
    const pulled = key(outside, { key: 'Tab' })
    expect(pulled.defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(first)

    const input = screen.getByLabelText('Terminal input')
    input.focus()
    expect(key(input, { key: 'Tab' }).defaultPrevented).toBe(false)
  })

  it('makes everything behind the popup inert while it is open', async () => {
    renderDashboard()
    await openPopup()
    expect(screen.getByRole('button', { name: 'Refresh', hidden: true }).closest('[inert]')).not.toBeNull()
    expect(card('busy-1').closest('[inert]')).not.toBeNull()
    expect(dialog().closest('[inert]')).toBeNull()

    fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' }))
    expect(screen.getByRole('button', { name: 'Refresh' }).closest('[inert]')).toBeNull()
  })
})

describe('TaskDashboard Type in pane: while open', () => {
  it('stays on the same task and terminal when a poll moves it, and says so', async () => {
    const state = tasksState()
    const { rerenderWith } = renderDashboard(state)
    await openPopup()
    setStatus('connected')

    rerenderWith(tasksState({ attach: state.attach, detach: state.detach }, ALL.map((t) => (t.id === 'wait-1' ? { ...t, state: 'busy' } : t))))

    expect(within(dialog()).getByRole('status')).toHaveTextContent('Moved to Working on the board. This terminal stays on review-api.')
    expect(terminals.mounts).toEqual(['board-0000000000000001'])
    expect(chip()).toHaveTextContent('Connected')
    const moved = screen.getByTestId('task-card-wait-1')
    expect(moved.closest('[data-column="busy"]')).not.toBeNull()
    expect(moved).toHaveTextContent('Typing')
  })

  it('says when the task is no longer listed, and keeps the terminal', async () => {
    const state = tasksState()
    const { rerenderWith } = renderDashboard(state)
    await openPopup()
    setStatus('connected')
    rerenderWith(tasksState({ attach: state.attach, detach: state.detach }, ALL.filter((t) => t.id !== 'wait-1')))
    expect(within(dialog()).getByRole('status')).toHaveTextContent('The board no longer lists this task.')
    expect(screen.getByTestId('task-terminal')).toBeInTheDocument()
  })

  it('shows a failed attach as not sent, and retries it', async () => {
    const state = tasksState({
      attach: vi.fn()
        .mockResolvedValueOnce({ ok: false, error: 'the tmux session has ended' })
        .mockResolvedValueOnce(attached('board-0000000000000002')),
    })
    renderDashboard(state)
    await openPopup()

    expect(chip()).toHaveTextContent('Failed')
    expect(within(dialog()).getByRole('alert')).toHaveTextContent(
      'Could not connect: the tmux session has ended. Input is not being sent.',
    )
    await act(async () => {
      fireEvent.click(within(dialog()).getByRole('button', { name: 'Retry' }))
    })
    expect(state.attach).toHaveBeenCalledTimes(2)
    expect(screen.getByTestId('task-terminal')).toHaveAttribute('data-session', 'board-0000000000000002')
  })

  it('shows a disconnect as not sent, and reconnects through a new attach request', async () => {
    const state = tasksState({
      attach: vi.fn()
        .mockResolvedValueOnce(attached('board-0000000000000001'))
        .mockResolvedValueOnce(attached('board-0000000000000001')),
    })
    renderDashboard(state)
    await openPopup()
    setStatus('connected')
    setStatus('disconnected')

    expect(chip()).toHaveTextContent('Disconnected')
    expect(within(dialog()).getByRole('alert')).toHaveTextContent('Disconnected. Input is not being sent.')
    await act(async () => {
      fireEvent.click(within(dialog()).getByRole('button', { name: 'Reconnect' }))
    })
    expect(state.attach).toHaveBeenCalledTimes(2)
    // The same attach is read again over a new WebSocket.
    expect(terminals.mounts).toEqual(['board-0000000000000001', 'board-0000000000000001'])
  })

  it('shows an ended tmux client as disconnected', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')
    setStatus('ended')
    expect(chip()).toHaveTextContent('Disconnected')
    expect(within(dialog()).getByRole('alert')).toHaveTextContent('The tmux client ended. Input is not being sent.')
  })

  it('a WebSocket that never opened is failed', async () => {
    renderDashboard()
    await openPopup()
    setStatus('failed')
    expect(chip()).toHaveTextContent('Failed')
    expect(within(dialog()).getByRole('button', { name: 'Retry' })).toBeInTheDocument()
  })

  //efficacy:exempt Pins the existing popup-to-App callback and attach cleanup; this PR changes App destination handling only.
  it('routes popup Open through the shared task opening callback and ends its attach', async () => {
    const { state, onOpenTask } = renderDashboard()
    await openPopup('wait-1')
    fireEvent.click(within(dialog()).getByRole('button', { name: /^Open:/ }))
    expect(onOpenTask).toHaveBeenCalledWith(waiting, expect.objectContaining({ kind: 'open' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(state.detach).toHaveBeenCalled()
  })

  it('offers Go to pane and says who sizes the window when a workspace pane shows the same session', async () => {
    const onOpenTask = vi.fn()
    const { state } = renderDashboard(tasksState(), onOpenTask)
    await openPopup('wait-pane')
    expect(dialog()).toHaveTextContent('Pane infra shows this tmux session too')
    expect(dialog()).toHaveTextContent('the window takes the size of the client that was used last')

    fireEvent.click(within(dialog()).getByRole('button', { name: /^Go to pane/ }))
    expect(onOpenTask).toHaveBeenCalledWith(withPane, expect.objectContaining({ kind: 'goto' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(state.detach).toHaveBeenCalled()
  })
})

describe('TaskDashboard Type in pane: two panes show the session', () => {
  it('lists both panes and says why it goes to neither', async () => {
    const twice: Workspace[] = [...workspaces, {
      id: 'more', title: 'More',
      layout: { direction: 'horizontal', children: [{ size: 100, pane: { id: 'p-infra-2', type: 'tmux', tmux_session: 'infra', title: 'infra 2' } }] },
    }]
    render(view(tasksState(), vi.fn(), twice))
    await openPopup('wait-pane')
    expect(dialog()).toHaveTextContent('Panes infra, infra 2 show this tmux session too')
    expect(within(dialog()).queryByRole('button', { name: /^(Go to pane|Open)/ })).toBeNull()
    expect(dialog()).toHaveTextContent(
      'Cannot open in a pane: shown in 2 panes (infra · Main, infra 2 · More); close all but one to go to it.')
  })
})

describe('TaskDashboard Type in pane: maximize', () => {
  it('toggles with the button, a header double-click and Cmd/Ctrl+Shift+Enter, without remounting the terminal', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')
    const maximize = within(dialog()).getByRole('button', { name: 'Maximize' })
    expect(maximize).toHaveAttribute('aria-pressed', 'false')

    fireEvent.click(maximize)
    expect(dialog()).toHaveAttribute('data-maximized', 'true')
    expect(within(dialog()).getByRole('button', { name: 'Restore size' })).toHaveAttribute('aria-pressed', 'true')

    fireEvent.doubleClick(within(dialog()).getByTestId('task-input-header'))
    expect(dialog()).toHaveAttribute('data-maximized', 'false')

    const input = screen.getByLabelText('Terminal input')
    input.focus()
    const reached = vi.fn()
    input.addEventListener('keydown', reached)
    key(input, { key: 'Enter', metaKey: true, shiftKey: true })
    expect(dialog()).toHaveAttribute('data-maximized', 'true')
    expect(reached).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(input)

    expect(terminals.mounts).toEqual(['board-0000000000000001'])
  })

  it('a double-click on a header button does not toggle', async () => {
    renderDashboard()
    await openPopup()
    fireEvent.doubleClick(within(dialog()).getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')?.getAttribute('data-maximized') ?? 'false').toBe('false')
  })

  it('opens maximized next time once maximized', async () => {
    renderDashboard()
    await openPopup()
    fireEvent.click(within(dialog()).getByRole('button', { name: 'Maximize' }))
    fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' }))

    await openPopup('idle-1')
    expect(dialog()).toHaveAttribute('data-maximized', 'true')
  })

  // efficacy:exempt unchanged by #385; it is reported only because the preview tests follow it.
  it('is a full sheet with no maximize on a narrow screen', async () => {
    setNarrow(true)
    window.localStorage.setItem('panemux:task-terminal-maximized', 'true')
    renderDashboard()
    await openPopup()
    expect(dialog()).toHaveAttribute('data-sheet', 'true')
    expect(dialog()).toHaveAttribute('data-maximized', 'false')
    expect(within(dialog()).queryByRole('button', { name: 'Maximize' })).toBeNull()
    expect(within(dialog()).queryByRole('button', { name: 'Restore size' })).toBeNull()

    key(window, { key: 'Enter', ctrlKey: true, shiftKey: true })
    expect(dialog()).toHaveAttribute('data-maximized', 'false')
    expect(window.localStorage.getItem('panemux:task-terminal-maximized')).toBe('true')
  })
})

// Keep React in scope for the JSX in the mock factory above.
void React

describe('TaskDashboard Type in pane: preview', () => {
  beforeEach(() => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify({
      status: 'ready', kind: 'file', url: '/preview/ab/mockups/index.html',
      path: '/workspace/user/review-api/mockups/index.html', host: '',
    })))
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  async function openPreview() {
    await act(async () => {
      terminals.onPreviewPath!('./mockups/index.html')
    })
  }

  it('opens a clicked path beside the terminal, through the attach, without remounting the terminal', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')

    await openPreview()

    const frame = within(dialog()).getByTitle('Preview of /workspace/user/review-api/mockups/index.html')
    expect(frame).toHaveAttribute('src', '/preview/ab/mockups/index.html')
    expect(globalThis.fetch).toHaveBeenCalledWith(
      '/api/sessions/board-0000000000000001/preview', expect.objectContaining({ method: 'POST' }),
    )
    expect(terminals.mounts).toEqual(['board-0000000000000001'])
    expect(within(dialog()).getByRole('separator', { name: 'Resize terminal and preview' })).toBeInTheDocument()

    fireEvent.click(within(dialog()).getByRole('button', { name: 'Close preview' }))
    expect(within(dialog()).queryByRole('region', { name: 'Preview' })).toBeNull()
    expect(terminals.mounts).toEqual(['board-0000000000000001'])
  })

  it('keeps the ratio per task', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')
    await openPreview()

    fireEvent.keyDown(within(dialog()).getByRole('separator'), { key: 'ArrowRight' })
    expect(window.localStorage.getItem('panemux:preview-split:task:wait-1')).toBe('55')
  })

  it('links paths in every task, on the panemux host or an SSH host (issue #387)', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')
    expect(typeof terminals.onPreviewPath).toBe('function')
    fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' }))

    await openPopup('idle-1')
    setStatus('connected')
    expect(within(dialog()).getByRole('heading', { name: 'docs' })).toBeInTheDocument()
    expect(typeof terminals.onPreviewPath).toBe('function')
  })

  it('hides the preview when the terminal disconnects', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')
    await openPreview()

    setStatus('disconnected')
    expect(within(dialog()).queryByRole('region', { name: 'Preview' })).toBeNull()
  })

  it('keeps Tab inside the popup past the preview, and Escape there does not close it', async () => {
    renderDashboard()
    await openPopup()
    setStatus('connected')
    await openPreview()

    const close = within(dialog()).getByRole('button', { name: 'Close preview' })
    close.focus()
    expect(key(close, { key: 'Escape' }).defaultPrevented).toBe(false)
    expect(screen.getByRole('dialog')).toBeInTheDocument()

    const buttons = within(dialog()).getAllByRole('button')
    const last = buttons[buttons.length - 1]
    last.focus()
    const wrapped = key(last, { key: 'Tab' })
    expect(wrapped.defaultPrevented).toBe(true)
    expect(dialog().contains(document.activeElement)).toBe(true)
  })
})


it('keeps a table attach and terminal mounted across view and sort changes', async () => {
  const { state } = renderDashboard()
  fireEvent.click(screen.getByRole('button', { name: 'Table' }))
  await act(async () => {
    fireEvent.click(within(screen.getByTestId('task-row-wait-1')).getByRole('button', { name: /^Type in pane:/ }))
  })
  const terminal = screen.getByTestId('task-terminal')
  const mounts = terminals.mounts.length
  // The toolbar is inert in a browser while typing. Drive its state here to
  // prove the common popup does not belong to either list's lifecycle.
  fireEvent.click(screen.getByRole('button', { name: 'Cards' }))
  fireEvent.click(screen.getByRole('button', { name: 'Table' }))
  fireEvent.click(screen.getByRole('button', { name: /Sort by Session/ }))
  expect(screen.getByTestId('task-terminal')).toBe(terminal)
  expect(terminals.mounts).toHaveLength(mounts)
  expect(state.attach).toHaveBeenCalledTimes(1)
  expect(state.detach).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Cards' }))
  fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' }))
  expect(typeIn('wait-1')).toHaveFocus()
})


it('keeps the popup attached across duplicated group moves and returns focus to the surviving copy', async () => {
  const state = tasksState({}, [{ ...waiting, labels: ['alpha', 'beta'] }])
  const { rerenderWith } = renderDashboard(state)
  fireEvent.change(screen.getByLabelText('Group tasks by'), { target: { value: 'label' } })
  const original = within(screen.getByRole('region', { name: 'alpha — Waiting for input' })).getByRole('button', { name: /^Type in pane:/ })
  await act(async () => { fireEvent.click(original) })
  setStatus('connected')
  const mounts = terminals.mounts.length
  rerenderWith(tasksState({ attach: state.attach, detach: state.detach }, [{ ...waiting, state: 'idle', labels: ['beta'] }]))
  expect(screen.getByTestId('task-terminal')).toBeInTheDocument()
  expect(terminals.mounts).toHaveLength(mounts)
  fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' }))
  expect(within(screen.getByRole('region', { name: 'beta — Idle' })).getByRole('button', { name: /^Type in pane:/ })).toHaveFocus()
})


it.each(['Cards', 'Table'])('returns focus to the visible %s list if the input task disappears', async mode => {
  const state = tasksState({}, [waiting])
  const { rerenderWith } = renderDashboard(state)
  fireEvent.click(screen.getByRole('button', { name: mode }))
  const list = screen.getByRole('region', { name: mode === 'Cards' ? 'Task board' : 'Task table' })
  const button = within(list).getByRole('button', { name: /^Type in pane:/ })
  await act(async () => { fireEvent.click(button) })
  rerenderWith(tasksState({ attach: state.attach, detach: state.detach }, []))
  fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' }))
  expect(list).toHaveFocus()
})


it('returns focus to the task selection action when a group move removes Type in pane', async () => {
  const state = tasksState({}, [{ ...waiting, labels: ['alpha'] }])
  const { rerenderWith } = renderDashboard(state)
  fireEvent.change(screen.getByLabelText('Group tasks by'), { target: { value: 'label' } })
  await openPopup()
  rerenderWith(tasksState({ attach: state.attach, detach: state.detach }, [{ ...waiting, state: 'busy', labels: ['beta'] }]))
  fireEvent.click(within(dialog()).getByRole('button', { name: 'Close' }))
  expect(within(screen.getByRole('region', { name: 'beta — Working' })).getByRole('button', { name: 'review-api' })).toHaveFocus()
})
