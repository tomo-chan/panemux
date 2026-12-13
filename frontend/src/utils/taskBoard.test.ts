import { describe, expect, it } from 'vitest'
import type { AgentInfo, Task, TaskHost, Workspace } from '../schemas'
import {
  TASK_COLUMNS,
  boardGroups,
  allLabels,
  applyTaskRecord,
  canRecord,
  actionUnavailableReason,
  canResume,
  hostCapability,
  isKnownAgent,
  launchableAgents,
  taskAction,
  findLaunchedTask,
  canSummarize,
  summaryNext,
  summaryRequestOnSelect,
  parseLabelInput,
  columnForState,
  columnForTask,
  filterTasks,
  labelColor,
  findTaskPane,
  findTaskPanes,
  formatElapsed,
  formatShortcut,
  isShortcut,
  groupIntoLanes,
  hostLabel,
  isLiveState,
  laneKeys,
  laneTitle,
  paneConfigForHost,
  paneConfigForTask,
  runningCount,
  taskInputAction,
  isTerminalCloseShortcut,
  isTerminalMaximizeShortcut,
  taskOpenAction,
  taskTitle,
  visibleColumns,
} from './taskBoard'

function task(overrides: Partial<Task> = {}): Task {
  return {
    id: 'local:claude:7c21e0a4',
    host: '',
    agent: 'claude',
    session_id: '7c21e0a4-1111-2222-3333-444455556666',
    cwd: '/workspace/user/panemux',
    state: 'busy',
    location: { kind: 'tmux', tmux_session: 'task-7c21', attachable: true },
    actions: { summary: { status: 'available' } },
    ...overrides,
  }
}

function workspace(id: string, panes: Array<Record<string, unknown>>): Workspace {
  return {
    id,
    title: id.toUpperCase(),
    layout: {
      direction: 'horizontal',
      children: [
        { size: 50, pane: panes[0] as Workspace['layout']['children'][number]['pane'] },
        {
          size: 50,
          direction: 'vertical',
          children: panes.slice(1).map((pane) => ({ size: 50, pane: pane as never })),
        },
      ],
    },
  }
}

describe('card board groups', () => {
  it.each(['none', 'host', 'label', 'repo'] as const)('retains every column and input order in %s groups', mode => {
    const tasks = [
      task({ id: 'first', labels: ['alpha', 'beta', 'alpha'], git: { repo: 'alpha' } }),
      task({ id: 'second', state: 'wait', labels: ['alpha'], git: { repo: 'alpha' } }),
      task({ id: 'third', state: 'busy', done: true }),
    ]
    const groups = boardGroups(groupIntoLanes(tasks, mode), false, mode)
    expect(groups.length).toBeGreaterThan(0)
    for (const group of groups) {
      expect(group.columns.map(c => c.id)).toEqual(['wait', 'busy', 'idle', 'other', 'stop'])
      expect(new Set(group.tasks.map(t => t.id)).size).toBe(group.tasks.length)
      expect(group.columns.flatMap(c => c.tasks).length).toBe(group.tasks.length)
      expect(group.columns.find(c => c.id === 'busy')?.tasks.map(t => t.id)).toEqual(group.tasks.filter(t => t.state === 'busy').map(t => t.id))
      expect(group.columns.find(c => c.id === 'stop')?.tasks).toEqual([])
    }
  })

  it.each([false, true])('uses the Done classification and keeps empty columns (showDone=%s)', showDone => {
    const tasks = [task({ id: 'live', done: true }), task({ id: 'done', state: 'stop', done: true })]
    const displayed = tasks.filter(t => showDone || columnForTask(t) !== 'done')
    const [group] = boardGroups(groupIntoLanes(displayed, 'host'), showDone, 'host')
    expect(group.tasks.map(t => t.id)).toEqual(showDone ? ['live', 'done'] : ['live'])
    expect(group.columns.find(c => c.id === 'busy')?.tasks.map(t => t.id)).toEqual(['live'])
    expect(group.columns.at(-1)?.id).toBe(showDone ? 'done' : 'stop')
  })

  it('keeps an empty ungrouped board and no empty grouped rows', () => {
    expect(boardGroups([], false, 'host')).toEqual([])
    expect(boardGroups([], false, 'none')[0].columns).toHaveLength(5)
  })

  it('keeps local and a connection named Local distinct with stable raw host keys', () => {
    const groups = groupIntoLanes([task({ id: 'ssh', host: 'Local' }), task({ id: 'here' })], 'host')
    expect(groups.map(g => [g.key, g.title, g.tasks.map(t => t.id)])).toEqual([
      ['', 'Local', ['here']], ['Local', 'Local (SSH)', ['ssh']],
    ])
  })
})

describe('TASK_COLUMNS', () => {
  it('puts every state in exactly one column, in the dashboard order', () => {
    expect(TASK_COLUMNS.map((column) => column.id)).toEqual(['wait', 'busy', 'idle', 'other', 'stop', 'done'])
    const states = TASK_COLUMNS.flatMap((column) => column.states)
    expect([...states].sort()).toEqual(['busy', 'idle', 'run', 'stop', 'unknown', 'wait'])
  })

  // efficacy:exempt unchanged by this branch; the new describe block after it falls inside its line range
  it('maps codex and unreadable sessions to the same column', () => {
    expect(columnForState('run')).toBe('other')
    expect(columnForState('unknown')).toBe('other')
    expect(columnForState('wait')).toBe('wait')
  })
})

describe('columnForTask', () => {
  it('puts a task marked done in the Done column only while it is stopped', () => {
    expect(columnForTask(task({ state: 'stop', done: true }))).toBe('done')
    expect(columnForTask(task({ state: 'stop' }))).toBe('stop')
    expect(columnForTask(task({ state: 'stop', done: false }))).toBe('stop')
  })

  it('keeps a running task marked done in the column of the state it reports', () => {
    expect(columnForTask(task({ state: 'wait', done: true }))).toBe('wait')
    expect(columnForTask(task({ state: 'busy', done: true }))).toBe('busy')
    expect(columnForTask(task({ state: 'idle', done: true }))).toBe('idle')
    expect(columnForTask(task({ state: 'unknown', done: true }))).toBe('other')
  })
})

describe('visibleColumns', () => {
  it('shows the Done column only when asked to', () => {
    expect(visibleColumns(false).map((column) => column.id)).toEqual(['wait', 'busy', 'idle', 'other', 'stop'])
    expect(visibleColumns(true).map((column) => column.id)).toEqual(['wait', 'busy', 'idle', 'other', 'stop', 'done'])
  })
})

describe('canRecord', () => {
  // efficacy:exempt unchanged by this branch; the new describe block after it falls inside its line range
  it('allows done and labels only on a task with a session id', () => {
    expect(canRecord(task())).toBe(true)
    expect(canRecord(task({ agent: 'codex', session_id: undefined, id: 'local:codex:pid-8' }))).toBe(false)
    expect(canRecord(task({ session_id: '' }))).toBe(false)
  })
})

describe('canResume', () => {
  const stopped = { state: 'stop' as const, location: { kind: 'none' as const, attachable: false } }

  it('offers resume where the server says the task has it and it is not unavailable', () => {
    expect(canResume(task({ ...stopped, actions: { resume: { status: 'available' } } }))).toBe(true)
    // unknown (the host was not probed) is tried; the server decides again.
    expect(canResume(task({ ...stopped, actions: { resume: { status: 'unknown', reason: 'not_probed' } } }))).toBe(true)
    expect(canResume(task({ ...stopped, actions: { resume: { status: 'unavailable', reason: 'cli_missing' } } }))).toBe(false)
    expect(canResume(task({ ...stopped, actions: {} }))).toBe(false)
    expect(canResume(task({ ...stopped, actions: undefined }))).toBe(false)
  })

  it('takes no account of the agent or the shape of the session id', () => {
    const available = { actions: { resume: { status: 'available' as const } } }
    expect(canResume(task({ ...stopped, ...available, agent: 'aider', session_id: 'my-session' }))).toBe(true)
  })
})

describe('taskAction', () => {
  it('is the action the server sent, or null when the task does not offer it', () => {
    const resume = { status: 'unavailable' as const, reason: 'cli_missing' }
    expect(taskAction(task({ actions: { resume } }), 'resume')).toEqual(resume)
    expect(taskAction(task({ actions: { resume } }), 'summary')).toBeNull()
    expect(taskAction(task({ actions: undefined }), 'resume')).toBeNull()
  })
})

describe('actionUnavailableReason', () => {
  it('is the detail the server gave, else a sentence for a known reason, else the reason itself', () => {
    expect(actionUnavailableReason({ status: 'unavailable', reason: 'cli_missing', detail: 'codex is not on PATH' }))
      .toBe('codex is not on PATH')
    expect(actionUnavailableReason({ status: 'unavailable', reason: 'cli_missing' })).toBe('its CLI is not installed on the host')
    expect(actionUnavailableReason({ status: 'unavailable', reason: 'session_info_missing' }))
      .toBe('the session information it needs is missing')
    expect(actionUnavailableReason({ status: 'unavailable', reason: 'quota_exhausted' })).toBe('quota_exhausted')
    expect(actionUnavailableReason({ status: 'unavailable' })).toBe('not available')
  })
})

describe('agent capabilities', () => {
  const agents: AgentInfo[] = [
    { id: 'claude', display_name: 'Claude Code', capabilities: ['collect', 'launch', 'resume'], notes: {} },
    { id: 'codex', display_name: 'Codex', capabilities: ['collect', 'launch'], notes: { launch: 'later' } },
    { id: 'cursor', display_name: 'Cursor', capabilities: ['detect', 'board'], notes: {} },
  ]

  it('starts only the agents that declare launch, in registry order', () => {
    expect(launchableAgents(agents).map((a) => a.id)).toEqual(['claude', 'codex'])
    expect(launchableAgents(undefined)).toEqual([])
  })

  it('knows an agent the registry lists, whatever it declares', () => {
    expect(isKnownAgent(agents, 'cursor')).toBe(true)
    expect(isKnownAgent(agents, 'aider')).toBe(false)
    // An answer without the list says nothing about the agent.
    expect(isKnownAgent(undefined, 'aider')).toBe(true)
  })

  it('reads what the host probe found of an agent capability, or null when it found nothing', () => {
    const host: TaskHost = {
      name: 'build-box', status: 'ok',
      availability: [
        { agent: 'claude', capability: 'launch', status: 'available' },
        { agent: 'codex', capability: 'launch', status: 'unavailable', reason: 'cli_missing' },
        { agent: 'codex', capability: 'resume', status: 'unavailable', reason: 'cli_missing' },
      ],
    }
    expect(hostCapability(host, 'codex', 'launch')).toEqual({ agent: 'codex', capability: 'launch', status: 'unavailable', reason: 'cli_missing' })
    expect(hostCapability(host, 'claude', 'launch')?.status).toBe('available')
    expect(hostCapability(host, 'cursor', 'launch')).toBeNull()
    expect(hostCapability(undefined, 'claude', 'launch')).toBeNull()
  })
})

describe('findLaunchedTask', () => {
  const codexLaunch = { host: 'build-box', agent: 'codex', tmux_session: 'task-0a1b2c3d' }
  const inSession = (overrides: Partial<Task>) =>
    task({
      host: 'build-box', agent: 'codex', location: { kind: 'tmux', tmux_session: 'task-0a1b2c3d', attachable: true },
      ...overrides,
    })

  it('finds a claude task by the id its launch named, and is then done waiting', () => {
    const started = task({ id: 'local:claude:new' })
    expect(findLaunchedTask([task(), started], { host: '', agent: 'claude', id: 'local:claude:new', tmux_session: 'task-new' }))
      .toEqual({ task: started, settled: true })
    expect(findLaunchedTask([task()], { host: '', agent: 'claude', id: 'local:claude:new', tmux_session: 'task-new' })).toBeNull()
  })

  it('finds a codex task by its tmux session, and keeps waiting until its session is known', () => {
    const noSession = inSession({ id: 'ssh:build-box:codex:pid-41', session_id: undefined, state: 'run' })
    const withSession = inSession({ id: 'ssh:build-box:codex:01a0e2b9', session_id: '01a0e2b9-d054-7cc2-9278-a5e25ebcc524' })
    expect(findLaunchedTask([noSession], codexLaunch)).toEqual({ task: noSession, settled: false })
    expect(findLaunchedTask([noSession, withSession], codexLaunch)).toEqual({ task: withSession, settled: true })
  })

  it('ignores a task of another host, agent or tmux session', () => {
    expect(findLaunchedTask([
      inSession({ host: '' }),
      inSession({ agent: 'claude' }),
      inSession({ location: { kind: 'tmux', tmux_session: 'task-other', attachable: true } }),
      inSession({ location: { kind: 'outside', attachable: false } }),
    ], codexLaunch)).toBeNull()
  })
})

describe('canSummarize', () => {
  it('summarizes where the server says the task has a summary that is not unavailable', () => {
    expect(canSummarize(task({ actions: { summary: { status: 'available' } } }))).toBe(true)
    expect(canSummarize(task({ actions: { summary: { status: 'unknown' } } }))).toBe(true)
    expect(canSummarize(task({ actions: { summary: { status: 'unavailable', reason: 'session_info_missing' } } }))).toBe(false)
    expect(canSummarize(task({ actions: {} }))).toBe(false)
    expect(canSummarize(task({ agent: 'aider', actions: { summary: { status: 'available' } } }))).toBe(true)
  })
})

describe('summaryNext', () => {
  it('is the first remaining item and how many remain', () => {
    expect(summaryNext({ state: 'ready', remaining: ['Run make check', 'Update docs', 'Open a PR'] }))
      .toEqual({ next: 'Run make check', left: 3 })
    expect(summaryNext({ state: 'ready', remaining: [] })).toBeNull()
    expect(summaryNext({ state: 'ready' })).toBeNull()
    expect(summaryNext(undefined)).toBeNull()
  })
})

describe('summaryRequestOnSelect', () => {
  const stopped = { state: 'stop' as const, location: { kind: 'none' as const, attachable: false } }

  it('requests stopped and unknown Codex summaries while leaving busy tasks to manual requests', () => {
    for (const state of ['stop', 'unknown'] as const) {
      expect(summaryRequestOnSelect(task({ agent: 'codex', state }), true)).toBe(true)
    }
    expect(summaryRequestOnSelect(task({ agent: 'codex', state: 'busy' }), true)).toBe(false)
  })

  it('asks for a stopped task that has no current summary, while summaries are on', () => {
    expect(summaryRequestOnSelect(task(stopped), true)).toBe(true)
    expect(summaryRequestOnSelect(task({ ...stopped, summary: { state: 'ready', text: 'x', outdated: true } }), true)).toBe(true)
    expect(summaryRequestOnSelect(task(stopped), false)).toBe(false)
    expect(summaryRequestOnSelect(task({ ...stopped, summary: { state: 'ready', text: 'x' } }), true)).toBe(false)
    expect(summaryRequestOnSelect(task({ ...stopped, summary: { state: 'pending' } }), true)).toBe(false)
    // A failure is retried by the button, not by selecting the task again.
    expect(summaryRequestOnSelect(task({ ...stopped, summary: { state: 'error', error: 'x' } }), true)).toBe(false)
    expect(summaryRequestOnSelect(task({ ...stopped, summary: { state: 'unreadable' } }), true)).toBe(false)
    expect(summaryRequestOnSelect(task({ ...stopped, actions: { summary: { status: 'unavailable', reason: 'session_info_missing' } } }), true)).toBe(false)
    expect(summaryRequestOnSelect(task({ ...stopped, actions: {} }), true)).toBe(false)
  })

  it('leaves running tasks to the poll', () => {
    for (const state of ['busy', 'wait', 'idle'] as const) {
      expect(summaryRequestOnSelect(task({ state }), true)).toBe(false)
    }
  })

  it('asks again for a log it could not read once the log has changed', () => {
    const unreadable = { state: 'unreadable' as const }
    expect(summaryRequestOnSelect(task({ ...stopped, summary: { ...unreadable, outdated: true } }), true)).toBe(true)
    expect(summaryRequestOnSelect(task({ state: 'unknown', summary: { ...unreadable, outdated: true } }), true)).toBe(true)
    expect(summaryRequestOnSelect(task({ state: 'unknown', summary: unreadable }), true)).toBe(false)
  })

  it('asks for a task in an unknown state, which the poll does not summarize', () => {
    expect(summaryRequestOnSelect(task({ state: 'unknown' }), true)).toBe(true)
    expect(summaryRequestOnSelect(task({ state: 'unknown', summary: { state: 'ready', text: 'x' } }), true)).toBe(false)
  })
})

describe('parseLabelInput', () => {
  it('splits on commas, trims, and drops empty entries and repeats', () => {
    expect(parseLabelInput(' payment, sprint-42 ,,payment ')).toEqual(['payment', 'sprint-42'])
    expect(parseLabelInput('')).toEqual([])
    expect(parseLabelInput(' , ')).toEqual([])
  })
})

describe('allLabels', () => {
  it('lists every label once, sorted', () => {
    expect(allLabels([
      task({ labels: ['zeta', 'alpha'] }),
      task({ labels: ['alpha', 'Beta'] }),
      task({ labels: undefined }),
      task({ labels: [] }),
    ])).toEqual(['alpha', 'Beta', 'zeta'])
    expect(allLabels([])).toEqual([])
  })
})

describe('labelColor', () => {
  it('gives a label the same color every time', () => {
    expect(labelColor('payment')).toBe(labelColor('payment'))
    expect(labelColor('payment')).toMatch(/^#[0-9a-f]{6}$/)
  })

  it('spreads different labels over the palette', () => {
    const colors = new Set(['a', 'b', 'c', 'd', 'e', 'f', 'g', 'h', 'docs', 'infra'].map(labelColor))
    expect(colors.size).toBeGreaterThan(3)
  })
})

describe('applyTaskRecord', () => {
  it('sets done and labels on the task the record names, and only on it', () => {
    const tasks = [
      task({ id: 'l', host: '', session_id: 's1' }),
      task({ id: 'r', host: 'dev-server', session_id: 's1' }),
      task({ id: 'c', host: '', agent: 'codex', session_id: 's1' }),
    ]
    const next = applyTaskRecord(tasks, { host: '', agent: 'claude', session_id: 's1', done: true, labels: ['x'] })
    expect(next.map((t) => [t.id, t.done, t.labels])).toEqual([
      ['l', true, ['x']],
      ['r', undefined, undefined],
      ['c', undefined, undefined],
    ])
    expect(tasks[0].done).toBeUndefined()
  })

  it('clears done and labels with an empty record', () => {
    const tasks = [task({ id: 'l', session_id: 's1', done: true, labels: ['x'] })]
    const next = applyTaskRecord(tasks, { host: '', agent: 'claude', session_id: 's1', done: false, labels: [] })
    expect(next[0].done).toBe(false)
    expect(next[0].labels).toEqual([])
  })
})

describe('hostLabel', () => {
  it('names the panemux host Local and keeps ssh connection names', () => {
    expect(hostLabel('')).toBe('Local')
    expect(hostLabel('dev-server')).toBe('dev-server')
  })
})

describe('taskTitle', () => {
  it('uses the last directory of the working directory', () => {
    expect(taskTitle(task({ cwd: '/workspace/user/panemux/' }))).toBe('panemux')
    expect(taskTitle(task({ cwd: '/' }))).toBe('/')
  })

  it('falls back to the session id, then to what kind of task it is', () => {
    expect(taskTitle(task({ cwd: undefined }))).toBe('Session 7c21e0a4')
    expect(taskTitle(task({ cwd: undefined, session_id: undefined, state: 'unknown' }))).toBe('claude session')
    expect(taskTitle(task({ cwd: undefined, session_id: undefined, agent: 'codex', state: 'run' }))).toBe(
      'codex session',
    )
  })
})

describe('filterTasks', () => {
  const tasks = [
    task({ id: 'a', cwd: '/workspace/user/panemux', git: { branch: 'feature/task-dashboard', pr_number: 253 } }),
    task({ id: 'b', host: 'dev-server', cwd: '/remote/home/demo/payment', git: { branch: 'PAY-418-retry' } }),
    task({ id: 'c', host: 'dev-server', cwd: undefined, session_id: 'ffee0011' }),
  ]

  // efficacy:exempt only the filter argument gained label: null; it pins stage 1 behavior this branch leaves as it was
  it('matches title, directory, branch, PR number and session id case-insensitively', () => {
    const ids = (query: string) => filterTasks(tasks, { query, host: null, label: null }).map((t) => t.id)
    expect(ids('')).toEqual(['a', 'b', 'c'])
    expect(ids('PANEMUX')).toEqual(['a'])
    expect(ids('pay-418')).toEqual(['b'])
    expect(ids('#253')).toEqual(['a'])
    expect(ids('253')).toEqual(['a'])
    expect(ids('ffee')).toEqual(['c'])
    expect(ids('  demo  ')).toEqual(['b'])
    expect(ids('nothing')).toEqual([])
  })

  // efficacy:exempt only the filter argument gained label: null; it pins #255 behavior this branch does not implement
  it('matches a reference that only the PR title carried', () => {
    const withRef = [
      ...tasks,
      task({ id: 'd', git: { branch: 'fix/retry', autolinks: [{ text: 'OPS-77', url: 'https://jira.example.com/browse/OPS-77' }] } }),
    ]
    expect(filterTasks(withRef, { query: 'ops-77', host: null, label: null }).map((t) => t.id)).toEqual(['d'])
  })

  it('matches the tmux session name and the summary text, ignoring case', () => {
    const described = [
      task({ id: 'session', location: { kind: 'tmux', tmux_session: 'Infra-Night', attachable: true } }),
      task({ id: 'summary', location: { kind: 'outside', attachable: false }, summary: { state: 'ready', text: '決済のリトライ処理を Refactor している' } }),
      task({
        id: 'pending',
        location: { kind: 'none', attachable: false },
        summary: { state: 'pending', text: 'Migrating the billing API', outdated: true },
      }),
      task({ id: 'bare', location: { kind: 'none', attachable: false }, summary: { state: 'pending' } }),
      task({ id: 'remote', host: 'dev-server', location: { kind: 'tmux', tmux_session: 'infra-day', attachable: true } }),
    ]
    const ids = (query: string, host: string | null = null) =>
      filterTasks(described, { query, host, label: null }).map((t) => t.id)
    expect(ids('infra-night')).toEqual(['session'])
    expect(ids('INFRA')).toEqual(['session', 'remote'])
    expect(ids('リトライ')).toEqual(['summary'])
    expect(ids('refactor')).toEqual(['summary'])
    expect(ids('billing')).toEqual(['pending'])
    expect(ids('infra', 'dev-server')).toEqual(['remote'])
    expect(ids('billing', 'dev-server')).toEqual([])
    expect(ids('nothing')).toEqual([])
    expect(ids('')).toEqual(['session', 'summary', 'pending', 'bare', 'remote'])

    const labeled = described.map((t) => (t.id === 'session' || t.id === 'pending' ? { ...t, labels: ['ops'] } : t))
    const withLabel = (query: string) => filterTasks(labeled, { query, host: null, label: 'ops' }).map((t) => t.id)
    expect(withLabel('infra')).toEqual(['session'])
    expect(withLabel('billing')).toEqual(['pending'])
    expect(withLabel('リトライ')).toEqual([])
  })

  // efficacy:exempt only the filter argument gained label: null; it pins stage 1 behavior this branch leaves as it was
  it('filters by host, where the empty name is the panemux host', () => {
    expect(filterTasks(tasks, { query: '', host: '', label: null }).map((t) => t.id)).toEqual(['a'])
    expect(filterTasks(tasks, { query: '', host: 'dev-server', label: null }).map((t) => t.id)).toEqual(['b', 'c'])
  })

  it('filters by label, together with the host and the query', () => {
    const labeled = [
      task({ id: 'a', labels: ['payment', 'sprint-42'] }),
      task({ id: 'b', host: 'dev-server', labels: ['sprint-42'] }),
      task({ id: 'c', labels: undefined }),
    ]
    const ids = (filter: { query?: string; host?: string | null; label: string | null }) =>
      filterTasks(labeled, { query: '', host: null, ...filter }).map((t) => t.id)
    expect(ids({ label: null })).toEqual(['a', 'b', 'c'])
    expect(ids({ label: 'sprint-42' })).toEqual(['a', 'b'])
    expect(ids({ label: 'payment' })).toEqual(['a'])
    expect(ids({ label: 'Payment' })).toEqual([])
    expect(ids({ label: 'sprint-42', host: 'dev-server' })).toEqual(['b'])
    expect(ids({ label: 'sprint-42', query: 'nothing' })).toEqual([])
  })
})

describe('lanes', () => {
  it('keys a task by each of its labels, or No label', () => {
    expect(laneKeys(task({ labels: ['payment', 'sprint-42'] }), 'label')).toEqual(['payment', 'sprint-42'])
    expect(laneKeys(task({ labels: [] }), 'label').map(laneTitle)).toEqual(['No label'])
    expect(laneKeys(task({ labels: undefined }), 'label').map(laneTitle)).toEqual(['No label'])
  })

  it('keeps a label named like a catch-all row apart from that row', () => {
    const lanes = groupIntoLanes(
      [task({ id: 'a', labels: ['No label'] }), task({ id: 'b' }), task({ id: 'c', labels: ['zeta'] })],
      'label',
    )
    expect(lanes.map((lane) => [lane.title, lane.tasks.map((t) => t.id)])).toEqual([
      ['No label', ['a']],
      ['zeta', ['c']],
      ['No label', ['b']],
    ])
    // Names an ordinary object inherits are ordinary names, not catch-all rows.
    for (const name of ['__proto__', 'constructor', 'toString', 'hasOwnProperty']) {
      const inherited = groupIntoLanes([task({ id: 'a', labels: [name] }), task({ id: 'b', labels: ['zeta'] }), task({ id: 'c' })], 'label')
      expect(inherited.map((lane) => [lane.title, lane.tasks.map((t) => t.id)]), name).toEqual([
        [name, ['a']],
        ['zeta', ['b']],
        ['No label', ['c']],
      ])
      expect(laneTitle(name)).toBe(name)
    }
    const repos = groupIntoLanes([task({ id: 'a', git: { repo: 'Not in a Git repository' } }), task({ id: 'b' })], 'repo')
    expect(repos.map((lane) => [lane.title, lane.tasks.map((t) => t.id)])).toEqual([
      ['Not in a Git repository', ['a']],
      ['Not in a Git repository', ['b']],
    ])
  })

  it('shows a task with two labels in both label lanes, and No label last', () => {
    const lanes = groupIntoLanes(
      [
        task({ id: '1', labels: ['sprint-42', 'payment'] }),
        task({ id: '2' }),
        task({ id: '3', labels: ['infra', 'sprint-42'] }),
      ],
      'label',
    )
    expect(lanes.map((lane) => [lane.title, lane.tasks.map((t) => t.id)])).toEqual([
      ['infra', ['3']],
      ['payment', ['1']],
      ['sprint-42', ['1', '3']],
      ['No label', ['2']],
    ])
  })

  it('keys a task by host or repository', () => {
    expect(laneKeys(task({ host: '' }), 'host')).toEqual([''])
    expect(laneKeys(task({ git: { repo: 'panemux' } }), 'repo')).toEqual(['panemux'])
    expect(laneKeys(task({ git: undefined }), 'repo').map(laneTitle)).toEqual(['Not in a Git repository'])
    expect(laneKeys(task(), 'none')).toEqual([''])
  })

  it('sorts lanes by name and keeps the catch-all lane last', () => {
    const lanes = groupIntoLanes(
      [
        task({ id: '1', git: { repo: 'zeta' } }),
        task({ id: '2' }),
        task({ id: '3', git: { repo: 'alpha' } }),
        task({ id: '4', git: { repo: 'zeta' } }),
      ],
      'repo',
    )
    expect(lanes.map((lane) => [lane.title, lane.tasks.map((t) => t.id)])).toEqual([
      ['alpha', ['3']],
      ['zeta', ['1', '4']],
      ['Not in a Git repository', ['2']],
    ])
  })

  it('is a single unnamed lane when not split', () => {
    const lanes = groupIntoLanes([task({ id: '1' }), task({ id: '2' })], 'none')
    expect(lanes).toEqual([{ key: '', title: '', tasks: [task({ id: '1' }), task({ id: '2' })] }])
  })
})

describe('findTaskPane', () => {
  const workspaces = [
    workspace('main', [
      { id: 'p-shell', type: 'local' },
      { id: 'p-docs', type: 'tmux', tmux_session: 'docs', title: 'docs' },
    ]),
    workspace('remote', [
      { id: 'p-infra', type: 'ssh_tmux', connection: 'dev-server', tmux_session: 'infra' },
      { id: 'p-other', type: 'ssh_tmux', connection: 'gpu-box', tmux_session: 'docs' },
    ]),
  ]

  it('finds a local tmux pane attached to the same session', () => {
    const found = findTaskPane(task({ location: { kind: 'tmux', tmux_session: 'docs', attachable: true } }), workspaces)
    expect(found).toEqual({ paneId: 'p-docs', paneTitle: 'docs', workspaceId: 'main', workspaceTitle: 'MAIN' })
  })

  it('finds an ssh_tmux pane only on the same connection', () => {
    const onDev = task({ host: 'dev-server', location: { kind: 'tmux', tmux_session: 'infra', attachable: true } })
    expect(findTaskPane(onDev, workspaces)?.paneId).toBe('p-infra')
    expect(findTaskPane({ ...onDev, host: 'gpu-box' }, workspaces)).toBeNull()
    const docsOnGpu = task({ host: 'gpu-box', location: { kind: 'tmux', tmux_session: 'docs', attachable: true } })
    expect(findTaskPane(docsOnGpu, workspaces)?.paneId).toBe('p-other')
  })

  // efficacy:exempt pins stage-1 behavior this branch keeps — a task with
  // neither a tmux session nor a pane id matches nothing, before and after.
  it('never matches a task with neither a tmux session nor a pane id', () => {
    expect(findTaskPane(task({ location: { kind: 'outside', attachable: false } }), workspaces)).toBeNull()
    expect(findTaskPane(task({ location: { kind: 'none', attachable: false } }), workspaces)).toBeNull()
    expect(findTaskPane(task({ location: { kind: 'tmux', attachable: false } }), workspaces)).toBeNull()
  })

  // PANEMUX_PANE_ID is only a claim made by a process's environment: it
  // opens a pane only when that pane is where such an agent can run.
  describe('an agent outside tmux (issue #254)', () => {
    const panes = [
      workspace('main', [
        { id: 'p-shell', type: 'local', title: 'shell' },
        { id: 'p-docs', type: 'tmux', tmux_session: 'docs' },
      ]),
      workspace('remote', [
        { id: 'p-dev', type: 'ssh', connection: 'dev-server' },
        { id: 'p-dev-tmux', type: 'ssh_tmux', connection: 'dev-server', tmux_session: 'infra' },
      ]),
    ]
    const outside = (paneId: string, host = '') =>
      task({ host, location: { kind: 'outside', pane_id: paneId, attachable: false } })

    it('finds the local pane its environment names for a task on the panemux host, and no other pane', () => {
      expect(findTaskPane(outside('p-shell'), panes)).toEqual({
        paneId: 'p-shell', paneTitle: 'shell', workspaceId: 'main', workspaceTitle: 'MAIN',
      })
      expect(findTaskPane(outside('p-dev'), panes)).toBeNull()
      expect(findTaskPane(outside('p-docs'), panes)).toBeNull()
      expect(findTaskPane(outside('pane-closed'), panes)).toBeNull()
    })

    it('finds the ssh pane its environment names only on the same connection as the task', () => {
      expect(findTaskPane(outside('p-dev', 'dev-server'), panes)?.paneId).toBe('p-dev')
      expect(findTaskPane(outside('p-dev', 'gpu-box'), panes)).toBeNull()
      expect(findTaskPane(outside('p-shell', 'dev-server'), panes)).toBeNull()
      expect(findTaskPane(outside('p-dev-tmux', 'dev-server'), panes)).toBeNull()
    })

    it('uses the pane id only while the agent runs outside tmux', () => {
      expect(findTaskPane(outside('p-shell'), panes)?.paneId).toBe('p-shell')
      const inTmux = task({ location: { kind: 'tmux', tmux_session: 'other', pane_id: 'p-shell', attachable: true } })
      expect(findTaskPane(inTmux, panes)).toBeNull()
      const stopped = task({ state: 'stop', location: { kind: 'none', pane_id: 'p-shell', attachable: false } })
      expect(findTaskPane(stopped, panes)).toBeNull()
    })
  })

  // Plan stage 3: a task is bound to a pane only when exactly one pane shows
  // it. Every view (board, attention, notifications, a pane's approval
  // notice) asks findTaskPane, so they agree.
  it('binds a task only when exactly one pane shows it', () => {
    const twice = [
      workspace('main', [{ id: 'p-a', type: 'tmux', tmux_session: 'docs', title: 'a' }]),
      workspace('more', [
        { id: 'p-b', type: 'tmux', tmux_session: 'docs', title: 'b' },
        { id: 'p-c', type: 'ssh_tmux', connection: 'gpu-box', tmux_session: 'docs' },
      ]),
    ]
    const docs = task({ location: { kind: 'tmux', tmux_session: 'docs', attachable: true } })
    expect(findTaskPanes(docs, twice).map((pane) => pane.paneId)).toEqual(['p-a', 'p-b'])
    expect(findTaskPane(docs, twice)).toBeNull()
    expect(findTaskPanes(docs, twice.slice(0, 1)).map((pane) => pane.paneId)).toEqual(['p-a'])
    expect(findTaskPane(docs, twice.slice(0, 1))?.paneId).toBe('p-a')
    expect(findTaskPanes(task({ location: { kind: 'tmux', tmux_session: 'none', attachable: true } }), twice))
      .toEqual([])
  })

  it('uses the pane id as the title when the pane has none', () => {
    const found = findTaskPane(
      task({ host: 'dev-server', location: { kind: 'tmux', tmux_session: 'infra', attachable: true } }),
      workspaces,
    )
    expect(found?.paneTitle).toBe('p-infra')
  })
})

describe('taskOpenAction', () => {
  // efficacy:exempt unchanged by the Type in pane branch (issue #284) — the red-check maps the
  // describe block appended below this one onto this test.
  it('goes to an existing pane, opens a new one, or says why it cannot', () => {
    const pane = { paneId: 'p', paneTitle: 'p', workspaceId: 'w', workspaceTitle: 'W' }
    expect(taskOpenAction(task(), [pane])).toEqual({ kind: 'goto', pane })
    expect(taskOpenAction(task(), [])).toEqual({ kind: 'open' })
    expect(taskOpenAction(task({ location: { kind: 'tmux', tmux_session: 'my work', attachable: false } }), []))
      .toEqual({ kind: 'unavailable', reason: 'tmux session name cannot be attached from a pane' })
    expect(taskOpenAction(task({ location: { kind: 'outside', attachable: false } }), []))
      .toEqual({ kind: 'unavailable', reason: 'running outside tmux, not in a panemux pane' })
    expect(taskOpenAction(task({ location: { kind: 'outside', pane_id: 'pane-closed', attachable: false } }), []))
      .toEqual({ kind: 'unavailable', reason: 'running outside tmux, in a pane no workspace holds' })
    expect(taskOpenAction(task({ location: { kind: 'outside', pane_id: 'p', attachable: false } }), [pane]))
      .toEqual({ kind: 'goto', pane })
    expect(taskOpenAction(task({ state: 'stop', location: { kind: 'none', attachable: false } }), []))
      .toEqual({ kind: 'unavailable', reason: 'not running' })
    expect(taskOpenAction(task({ agent: 'codex', location: { kind: 'daemon', attachable: false } }), []))
      .toEqual({ kind: 'unavailable', reason: "run by codex's shared daemon, in a pane it cannot tell" })
  })

  it('goes to no pane when two show the task, and opens no third one', () => {
    const a = { paneId: 'a', paneTitle: 'docs', workspaceId: 'w', workspaceTitle: 'W' }
    const b = { paneId: 'b', paneTitle: 'docs 2', workspaceId: 'v', workspaceTitle: 'V' }
    expect(taskOpenAction(task(), [a, b])).toEqual({
      kind: 'unavailable', reason: 'shown in 2 panes (docs · W, docs 2 · V); close all but one to go to it',
    })
  })
})

describe('taskInputAction', () => {
  const pane = { paneId: 'p', paneTitle: 'p', workspaceId: 'w', workspaceTitle: 'W' }

  it('offers Type in pane for a waiting or idle task in an attachable tmux session, with or without a pane', () => {
    expect(taskInputAction(task({ state: 'wait' }), null)).toEqual({ kind: 'available' })
    expect(taskInputAction(task({ state: 'idle', host: 'dev-server' }), null)).toEqual({ kind: 'available' })
    expect(taskInputAction(task({ state: 'wait' }), pane)).toEqual({ kind: 'available' })
  })

  it('offers nothing, and gives no reason, for a task that is not waiting or idle', () => {
    for (const state of ['busy', 'run', 'unknown', 'stop'] as const) {
      expect(taskInputAction(task({ state }), null)).toBeNull()
    }
  })

  it('says why a waiting or idle task cannot be typed into from the board', () => {
    expect(taskInputAction(task({ state: 'wait', location: { kind: 'tmux', tmux_session: 'my work', attachable: false } }), null))
      .toEqual({ kind: 'unavailable', reason: 'its tmux session name cannot be attached' })
    expect(taskInputAction(task({ state: 'idle', location: { kind: 'outside', pane_id: 'p', attachable: false } }), pane))
      .toEqual({ kind: 'unavailable', reason: 'running outside tmux; use Go to pane' })
    expect(taskInputAction(task({ state: 'idle', location: { kind: 'outside', pane_id: 'gone', attachable: false } }), null))
      .toEqual({ kind: 'unavailable', reason: 'running outside tmux' })
    expect(taskInputAction(task({ state: 'wait', agent: 'codex', location: { kind: 'daemon', attachable: false } }), null))
      .toEqual({ kind: 'unavailable', reason: "run by codex's shared daemon" })
    expect(taskInputAction(task({ state: 'idle', location: { kind: 'none', attachable: false } }), null))
      .toEqual({ kind: 'unavailable', reason: 'not in a tmux session' })
    expect(taskInputAction(task({ state: 'wait', location: { kind: 'tmux', attachable: true } }), null))
      .toEqual({ kind: 'unavailable', reason: 'not in a tmux session' })
  })
})

describe('terminal popup shortcuts', () => {
  const key = (init: KeyboardEventInit) => new KeyboardEvent('keydown', init)

  it('closes on Cmd/Ctrl+Shift+Escape only', () => {
    expect(isTerminalCloseShortcut(key({ key: 'Escape', metaKey: true, shiftKey: true }))).toBe(true)
    expect(isTerminalCloseShortcut(key({ key: 'Escape', ctrlKey: true, shiftKey: true }))).toBe(true)
    expect(isTerminalCloseShortcut(key({ key: 'Escape' }))).toBe(false)
    expect(isTerminalCloseShortcut(key({ key: 'Escape', shiftKey: true }))).toBe(false)
    expect(isTerminalCloseShortcut(key({ key: 'Escape', ctrlKey: true }))).toBe(false)
    expect(isTerminalCloseShortcut(key({ key: 'Enter', ctrlKey: true, shiftKey: true }))).toBe(false)
  })

  it('maximizes on Cmd/Ctrl+Shift+Enter only', () => {
    expect(isTerminalMaximizeShortcut(key({ key: 'Enter', metaKey: true, shiftKey: true }))).toBe(true)
    expect(isTerminalMaximizeShortcut(key({ key: 'Enter', ctrlKey: true, shiftKey: true }))).toBe(true)
    expect(isTerminalMaximizeShortcut(key({ key: 'Enter', shiftKey: true }))).toBe(false)
    expect(isTerminalMaximizeShortcut(key({ key: 'Enter', metaKey: true }))).toBe(false)
    expect(isTerminalMaximizeShortcut(key({ key: 'Escape', metaKey: true, shiftKey: true }))).toBe(false)
  })
})

describe('paneConfigForTask', () => {
  it('builds a tmux pane for the panemux host and an ssh_tmux pane for a connection', () => {
    expect(paneConfigForTask(task(), 'pane-1')).toEqual({
      id: 'pane-1', type: 'tmux', tmux_session: 'task-7c21', title: 'task-7c21',
    })
    expect(paneConfigForTask(task({ host: 'dev-server' }), 'pane-2')).toEqual({
      id: 'pane-2', type: 'ssh_tmux', connection: 'dev-server', tmux_session: 'task-7c21', title: 'task-7c21',
    })
  })

  // efficacy:exempt unchanged by this branch; the new describe block after it falls inside its line range
  it('refuses a task that has no attachable tmux session', () => {
    expect(paneConfigForTask(task({ location: { kind: 'outside', attachable: false } }), 'x')).toBeNull()
    expect(paneConfigForTask(task({ location: { kind: 'tmux', tmux_session: 'a b', attachable: false } }), 'x'))
      .toBeNull()
  })
})

describe('paneConfigForHost', () => {
  it('builds an ssh pane titled after the host', () => {
    expect(paneConfigForHost('gpu-box', 'ssh', undefined, 'pane-1')).toEqual({
      id: 'pane-1', type: 'ssh', connection: 'gpu-box', title: 'gpu-box',
    })
  })

  it('builds an ssh_tmux pane on the session the server named', () => {
    expect(paneConfigForHost('gpu-box', 'ssh_tmux', 'gpu-box-1a2b3c4d', 'pane-2')).toEqual({
      id: 'pane-2', type: 'ssh_tmux', connection: 'gpu-box', tmux_session: 'gpu-box-1a2b3c4d', title: 'gpu-box-1a2b3c4d',
    })
  })

  it('refuses the panemux host, an ssh_tmux pane without a session, and an ssh pane with one', () => {
    expect(paneConfigForHost('', 'ssh', undefined, 'x')).toBeNull()
    expect(paneConfigForHost('gpu-box', 'ssh_tmux', undefined, 'x')).toBeNull()
    expect(paneConfigForHost('gpu-box', 'ssh_tmux', '', 'x')).toBeNull()
    expect(paneConfigForHost('gpu-box', 'ssh', 'gpu-box-1a2b3c4d', 'x')).toBeNull()
  })
})

describe('counts', () => {
  const tasks = [
    task({ id: '1', state: 'wait' }),
    task({ id: '2', state: 'busy' }),
    task({ id: '3', state: 'run', host: 'dev-server' }),
    task({ id: '4', state: 'stop' }),
    task({ id: '5', state: 'unknown' }),
    task({ id: '6', state: 'wait', host: 'dev-server' }),
  ]

  it('counts running agents per host', () => {
    expect(runningCount(tasks, '')).toBe(2)
    expect(runningCount(tasks, 'dev-server')).toBe(2)
    expect(runningCount(tasks, 'gpu-box')).toBe(0)
  })

  it('treats only process-backed states as live', () => {
    expect(['busy', 'wait', 'idle', 'run', 'unknown', 'stop'].filter((s) => isLiveState(s as Task['state'])))
      .toEqual(['busy', 'wait', 'idle', 'run'])
  })
})

describe('formatElapsed', () => {
  const now = Date.parse('2026-09-25T12:00:00Z')
  it.each([
    ['2026-09-25T11:59:40Z', 'just now'],
    ['2026-09-25T11:59:00Z', '1m'],
    ['2026-09-25T11:57:00Z', '3m'],
    ['2026-09-25T10:00:00Z', '2h'],
    ['2026-09-23T12:00:00Z', '2d'],
    ['2026-09-25T12:05:00Z', 'just now'],
  ])('%s is %s', (since, expected) => {
    expect(formatElapsed(since, now)).toBe(expected)
  })

  it('is empty without a time or with one that does not parse', () => {
    expect(formatElapsed(undefined, now)).toBe('')
    expect(formatElapsed('yesterday', now)).toBe('')
  })
})

describe('shortcuts', () => {
  const key = (init: KeyboardEventInit) => new KeyboardEvent('keydown', init)

  it('matches Cmd or Ctrl with Shift and the letter, in either case', () => {
    expect(isShortcut(key({ key: 'S', ctrlKey: true, shiftKey: true }), 'S')).toBe(true)
    expect(isShortcut(key({ key: 's', metaKey: true, shiftKey: true }), 'S')).toBe(true)
    expect(isShortcut(key({ key: 'J', ctrlKey: true, shiftKey: true }), 'j')).toBe(true)
  })

  it('does not match without both modifiers or with another letter', () => {
    expect(isShortcut(key({ key: 'S', shiftKey: true }), 'S')).toBe(false)
    expect(isShortcut(key({ key: 's', ctrlKey: true }), 'S')).toBe(false)
    expect(isShortcut(key({ key: 'K', ctrlKey: true, shiftKey: true }), 'S')).toBe(false)
  })

  it('labels the shortcut for the platform', () => {
    expect(formatShortcut('S', true)).toBe('⌘⇧S')
    expect(formatShortcut('s', false)).toBe('Ctrl+Shift+S')
  })
})
