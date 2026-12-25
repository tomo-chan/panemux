import { describe, expect, it } from 'vitest'
import type { TaskEventTask } from '../schemas'
import {
  applyTaskEventFrame,
  overlayAvailabilityActions,
  overlayHostAvailability,
  isWaitVisible,
  taskWaitNotification,
  attentionFromStore,
  createWaitIdRecord,
  overlayTaskEvents,
  permissionWaitsFromStore,
  taskWaitStarts,
  type TaskEventStore,
} from './taskEvents'
import type { Task } from '../schemas'

const EPOCH = 'e0'

function view(id: string, overrides: Partial<TaskEventTask> = {}): TaskEventTask {
  return {
    id,
    host: '',
    agent: 'claude',
    session_id: id,
    cwd: '/workspace/user/project',
    state: 'busy',
    location: { kind: 'tmux', tmux_session: `s-${id}`, attachable: true },
    ...overrides,
  }
}

function waiting(id: string, waitId: string, overrides: Partial<TaskEventTask> = {}): TaskEventTask {
  return view(id, { state: 'wait', waiting_for: 'input needed', wait_id: waitId, ...overrides })
}

function snapshot(seq: number, tasks: TaskEventTask[], hosts = [{ name: '', status: 'ok' }], epoch = EPOCH) {
  return { type: 'snapshot', epoch, seq, hosts, tasks, availability: [], host_tools: [] }
}

function taskFrame(seq: number, op: 'added' | 'changed' | 'removed', task: TaskEventTask, prevState?: string, epoch = EPOCH) {
  return { type: 'task', epoch, seq, op, task, ...(prevState ? { prev_state: prevState } : {}) }
}

function storeOf(frames: unknown[]): TaskEventStore {
  let store: TaskEventStore | null = null
  for (const frame of frames) {
    const result = applyTaskEventFrame(store, frame)
    if (!result.ok) throw new Error(`frame rejected: ${result.reason}`)
    store = result.store
  }
  if (!store) throw new Error('no frames')
  return store
}

// Issue #404: the codex permission requests a pane offers Input given for.
describe('permissionWaitsFromStore', () => {
  const PERMISSION = 'a permission request from codex'
  const permission = (id: string, waitId: string, overrides: Partial<TaskEventTask> = {}) =>
    waiting(id, waitId, { agent: 'codex', waiting_for: PERMISSION, ...overrides })

  it('lists each codex task waiting on a recorded permission request, on a host that is ok', () => {
    const store = storeOf([snapshot(1, [
      permission('a', 'w1-a'),
      permission('q', 'w1-q', { waiting_for: 'an answer to a question' }),
      permission('c', 'w1-c', { agent: 'claude' }),
      permission('e', 'e1-e0-1'),
      permission('n', 'w1-n', { wait_id: undefined }),
      permission('b', 'w1-b', { state: 'busy' }),
      permission('g', 'w1-g', { host: 'gpu' }),
    ], [{ name: '', status: 'ok' }, { name: 'gpu', status: 'error' }])])

    expect(permissionWaitsFromStore(store, new Set()).map((task) => task.id)).toEqual(['a'])
  })

  it('leaves out a request this tab marked Input given', () => {
    const store = storeOf([snapshot(1, [permission('a', 'w1-a'), permission('b', 'w1-b')])])

    expect(permissionWaitsFromStore(store, new Set(['w1-a'])).map((task) => task.id)).toEqual(['b'])
  })
})

describe('applyTaskEventFrame', () => {
  it('starts from a snapshot and applies each change after it in order', () => {
    const store = storeOf([
      snapshot(10, [view('a')], [{ name: '', status: 'ok' }, { name: 'gpu', status: 'pending' }]),
      taskFrame(11, 'changed', waiting('a', 'w1-a'), 'busy'),
      taskFrame(12, 'added', view('b', { host: 'gpu' })),
      { type: 'host', epoch: EPOCH, seq: 13, op: 'changed', host: { name: 'gpu', status: 'error', error: 'timeout' } },
      taskFrame(14, 'removed', view('b', { host: 'gpu' }), 'busy'),
      { type: 'host', epoch: EPOCH, seq: 15, op: 'added', host: { name: 'box', status: 'pending' } },
      { type: 'host', epoch: EPOCH, seq: 16, op: 'removed', host: { name: 'box', status: 'pending' } },
    ])

    expect(store.seq).toBe(16)
    expect(store.epoch).toBe(EPOCH)
    expect([...store.tasks.keys()]).toEqual(['a'])
    expect(store.tasks.get('a')?.wait_id).toBe('w1-a')
    expect(store.hosts.get('gpu')).toEqual({ name: 'gpu', status: 'error', error: 'timeout' })
    expect(store.hosts.has('box')).toBe(false)
  })


  it('keeps availability from the snapshot and replaces it from availability frames', () => {
    const available = [{ agent: 'claude', capability: 'resume', status: 'available' as const }]
    const missing = [{ agent: 'claude', capability: 'resume', status: 'unavailable', reason: 'cli_missing' }]
    const store = storeOf([
      { ...snapshot(10, [view('a')]), availability: [{ host: '', availability: available }] },
      { type: 'availability', epoch: EPOCH, seq: 11, host: '', availability: missing },
    ])

    expect(store.availability.get('')).toEqual(missing)
  })

  it('drops availability when its host is removed', () => {
    const store = storeOf([
      { ...snapshot(10, [], [{ name: 'gpu', status: 'ok' }]), availability: [{ host: 'gpu', availability: [], host_tools: [] }] },
      { type: 'host', epoch: EPOCH, seq: 11, op: 'removed', host: { name: 'gpu', status: 'ok' } },
    ])

    expect(store.availability.has('gpu')).toBe(false)
  })


  it('keeps host tools from the snapshot and replaces one tool from host_tool frames', () => {
    const hook = { host: '', tool: 'codex-hook', revision: 1, state: { status: 'outdated', auto_update: false } }
    const agmsg = { host: '', tool: 'agmsg', revision: 3, state: { status: 'installed', version: '1.2.0', auto_update: true } }
    const store = storeOf([
      { ...snapshot(10, [view('a')]), host_tools: [hook, agmsg] },
      { type: 'host_tool', epoch: EPOCH, seq: 11, host: '', tool: 'codex-hook', revision: 2,
        state: { status: 'installed', auto_update: false } },
    ])

    expect(store.hostTools.get(`${''}\0codex-hook`)).toMatchObject({ revision: 2, state: { status: 'installed' } })
    expect(store.hostTools.get(`${''}\0agmsg`)).toMatchObject({ revision: 3, state: { status: 'installed' } })
  })

  it('drops every host tool when its host is removed', () => {
    const tool = { host: 'gpu', tool: 'agmsg', revision: 1, state: { status: 'installed', auto_update: false } }
    const store = storeOf([
      { ...snapshot(10, [], [{ name: 'gpu', status: 'ok' }]), host_tools: [tool] },
      { type: 'host', epoch: EPOCH, seq: 11, op: 'removed', host: { name: 'gpu', status: 'ok' } },
    ])

    expect([...store.hostTools.values()]).toEqual([])
  })

  it('takes a touch frame as the next position and changes nothing else', () => {
    const before = storeOf([snapshot(10, [view('a')])])
    const result = applyTaskEventFrame(before, { type: 'touch', epoch: EPOCH, seq: 11, topic: 'sessions' })
    expect(result.ok && result.store.seq).toBe(11)
    expect(result.ok && result.store.tasks).toBe(before.tasks)
    expect(applyTaskEventFrame(before, { type: 'touch', epoch: EPOCH, seq: 12, topic: 'sessions' }).ok).toBe(false)
  })

  it('replaces everything it held when a snapshot arrives', () => {
    const store = storeOf([
      snapshot(1, [view('a'), view('b')]),
      snapshot(40, [view('c')], [], 'e1'),
    ])
    expect([...store.tasks.keys()]).toEqual(['c'])
    expect(store.hosts.size).toBe(0)
    expect(store).toMatchObject({ epoch: 'e1', seq: 40 })
  })

  it.each([
    ['a change before any snapshot', null, taskFrame(1, 'added', view('a'))],
    ['a gap in seq', 'store', taskFrame(12, 'added', view('b'))],
    ['seq going back', 'store', taskFrame(10, 'added', view('b'))],
    ['the same seq again', 'store', taskFrame(10, 'added', view('b'))],
    ['a different epoch', 'store', taskFrame(11, 'added', view('b'), undefined, 'other')],
    ['an unknown type out of place', 'store', { type: 'heartbeat', epoch: EPOCH, seq: 12 }],
    ['an unknown type of another epoch', 'store', { type: 'heartbeat', epoch: 'other', seq: 11 }],
    ['an unknown type before the snapshot', null, { type: 'heartbeat', epoch: EPOCH, seq: 11 }],
    ['a frame failing its schema', 'store', { type: 'task', epoch: EPOCH, seq: 11, op: 'added', task: { id: 'b' } }],
    ['a task state that is never published', 'store', taskFrame(11, 'added', view('b', { state: 'stop' as never }))],
    ['something that is not an object', 'store', 'nonsense'],
  ])('asks for a fresh snapshot on %s', (_name, start, frame) => {
    const base = start === 'store' ? storeOf([snapshot(10, [view('a')])]) : null
    const result = applyTaskEventFrame(base, frame)
    expect(result.ok).toBe(false)
  })

  it.each([
    ['a type this build does not know', { type: 'heartbeat', epoch: EPOCH, seq: 11 }],
    ['a touch of a topic this build does not know', { type: 'touch', epoch: EPOCH, seq: 11, topic: 'workspaces' }],
  ])('skips %s, taking its place in seq', (_name, frame) => {
    const before = storeOf([snapshot(10, [view('a')])])
    const result = applyTaskEventFrame(before, frame)
    expect(result).toEqual({ ok: true, store: { ...before, seq: 11 }, frame: null })
  })
})

describe('taskWaitStarts', () => {
  const before = storeOf([snapshot(1, [view('a'), waiting('w', 'w1-old')])])

  it.each([
    ['every waiting task in a snapshot', snapshot(5, [waiting('a', 'w1-a'), view('b'), waiting('c', 'e1-x-3')]), ['a', 'c']],
    ['a task added already waiting', taskFrame(2, 'added', waiting('n', 'w1-n')), ['n']],
    ['a task changed into wait', taskFrame(2, 'changed', waiting('a', 'w1-a'), 'busy'), ['a']],
    ['a waiting task given a new wait_id', taskFrame(2, 'changed', waiting('w', 'w1-new'), 'wait'), ['w']],
    ['a waiting task whose other fields changed', taskFrame(2, 'changed', waiting('w', 'w1-old', { cwd: '/tmp/sample-project' }), 'wait'), []],
    ['a task added busy', taskFrame(2, 'added', view('n')), []],
    ['a task leaving wait', taskFrame(2, 'changed', view('w', { state: 'idle' }), 'wait'), []],
    ['a waiting task removed', taskFrame(2, 'removed', waiting('w', 'w1-old'), 'wait'), []],
    ['a host change', { type: 'host', epoch: EPOCH, seq: 2, op: 'changed', host: { name: '', status: 'error' } }, []],
  ])('finds %s', (_name, frame, ids) => {
    const result = applyTaskEventFrame(before, frame)
    if (!result.ok || !result.frame) throw new Error('frame not applied')
    expect(taskWaitStarts(before, result.frame, result.store).map((task) => task.id)).toEqual(ids)
  })

  it.each(['pending', 'connecting', 'error'])('finds no wait in a snapshot whose host is %s, nor when the host answers', (status) => {
    const snap = snapshot(1, [waiting('a', 'w1-a', { host: 'gpu' }), waiting('b', 'w1-b')], [{ name: '', status: 'ok' }, { name: 'gpu', status }])
    const first = applyTaskEventFrame(null, snap)
    if (!first.ok || !first.frame) throw new Error('frame not applied')
    expect(taskWaitStarts(null, first.frame, first.store).map((task) => task.id)).toEqual(['b'])

    const answered = applyTaskEventFrame(first.store, { type: 'host', epoch: EPOCH, seq: 2, op: 'changed', host: { name: 'gpu', status: 'ok' } })
    if (!answered.ok || !answered.frame) throw new Error('frame not applied')
    expect(taskWaitStarts(first.store, answered.frame, answered.store)).toEqual([])
  })
})

describe('attentionFromStore', () => {
  const none = new Set<string>()
  const hostFrame = (seq: number, status: string) => ({ type: 'host', epoch: EPOCH, seq, op: 'changed', host: { name: 'gpu', status } })
  const gpu = (status: string) => [{ name: '', status: 'ok' }, { name: 'gpu', status }]

  // The attention after each frame, as task ids.
  function attentionOf(frames: unknown[], cleared: ReadonlySet<string> = none): string[][] {
    let store: TaskEventStore | null = null
    const out: string[][] = []
    for (const raw of frames) {
      const result = applyTaskEventFrame(store, raw)
      if (!result.ok) throw new Error(result.reason)
      store = result.store
      out.push([...attentionFromStore(store, cleared).keys()].sort())
    }
    return out
  }

  it('flags each task in wait on a host that is ok, or that the stream does not list, with its latest view', () => {
    const store = storeOf([snapshot(1, [waiting('a', 'w1-a'), waiting('far', 'w1-f', { host: 'unlisted' }), view('b'), view('i', { state: 'idle' }), view('r', { state: 'run' }), view('u', { state: 'unknown' })])])
    const flags = attentionFromStore(store, none)
    expect([...flags.keys()].sort()).toEqual(['a', 'far'])
    expect(flags.get('a')).toBe(store.tasks.get('a'))
  })

  it.each(['pending', 'connecting', 'error'])('does not flag a wait while its host is %s', (status) => {
    expect(attentionOf([snapshot(1, [waiting('a', 'w1-a', { host: 'gpu' })], gpu(status))])).toEqual([[]])
  })

  it('does not flag a wait this tab cleared', () => {
    expect(attentionOf([snapshot(1, [waiting('a', 'w1-a'), waiting('b', 'w1-b')])], new Set(['w1-b']))).toEqual([['a']])
  })

  it('flags a wait kept from before once its host answers with it still there, and never one that ended meanwhile', () => {
    expect(attentionOf([
      snapshot(1, [waiting('kept', 'w1-k', { host: 'gpu' }), waiting('ended', 'w1-e', { host: 'gpu' })], gpu('pending')),
      // The host's status comes first, then the difference from what was kept.
      hostFrame(2, 'ok'),
      taskFrame(3, 'changed', view('ended', { host: 'gpu' }), 'wait'),
    ]).map((ids) => ids.filter((id) => id === 'kept'))).toEqual([[], ['kept'], ['kept']])
  })

  it('follows a wait through its start and end', () => {
    expect(attentionOf([
      snapshot(1, [view('a')]),
      taskFrame(2, 'changed', waiting('a', 'w1-a'), 'busy'),
      taskFrame(3, 'changed', waiting('a', 'w1-b'), 'wait'),
      taskFrame(4, 'changed', view('a', { state: 'idle' }), 'wait'),
      taskFrame(5, 'changed', waiting('a', 'w1-c'), 'idle'),
      taskFrame(6, 'removed', waiting('a', 'w1-c'), 'wait'),
    ])).toEqual([[], ['a'], ['a'], [], ['a'], []])
  })

  it('drops the flag while the host fails or the task reads unknown, and gives it back when the wait is seen again', () => {
    expect(attentionOf([
      snapshot(1, [waiting('a', 'w1-a', { host: 'gpu' })], gpu('ok')),
      hostFrame(2, 'error'),
      hostFrame(3, 'ok'),
      taskFrame(4, 'changed', view('a', { host: 'gpu', state: 'unknown' }), 'wait'),
      taskFrame(5, 'changed', waiting('a', 'w1-a', { host: 'gpu' }), 'unknown'),
    ])).toEqual([['a'], [], ['a'], [], ['a']])
  })
})

describe('createWaitIdRecord', () => {
  function memoryStorage(): Storage {
    const values = new Map<string, string>()
    return {
      get length() { return values.size },
      clear: () => values.clear(),
      getItem: (key) => values.get(key) ?? null,
      key: (index) => [...values.keys()][index] ?? null,
      removeItem: (key) => { values.delete(key) },
      setItem: (key, value) => { values.set(key, value) },
    }
  }

  it('remembers IDs across instances backed by the same storage', () => {
    const storage = memoryStorage()
    createWaitIdRecord('k', () => storage).add('w1-a')
    expect(createWaitIdRecord('k', () => storage).has('w1-a')).toBe(true)
    expect(createWaitIdRecord('other', () => storage).has('w1-a')).toBe(false)
  })

  it('keeps only the IDs a snapshot still holds', () => {
    const storage = memoryStorage()
    const record = createWaitIdRecord('k', () => storage)
    record.add('w1-a')
    record.add('w1-b')
    record.retainOnly(new Set(['w1-b']))
    expect(record.has('w1-a')).toBe(false)
    expect(createWaitIdRecord('k', () => storage).has('w1-b')).toBe(true)
  })

  it('keeps at most the 500 newest', () => {
    const record = createWaitIdRecord('k', () => memoryStorage())
    for (let i = 0; i < 501; i += 1) record.add(`w1-${i}`)
    expect(record.has('w1-0')).toBe(false)
    expect(record.has('w1-1')).toBe(true)
    expect(record.has('w1-500')).toBe(true)
  })

  it('lives in memory when session storage throws', () => {
    const record = createWaitIdRecord('k', () => { throw new Error('denied') })
    record.add('w1-a')
    expect(record.has('w1-a')).toBe(true)
  })

  it('ignores a stored value that is not a list of IDs', () => {
    const storage = memoryStorage()
    storage.setItem('k', '{"not":"a list"}')
    expect(createWaitIdRecord('k', () => storage).has('not')).toBe(false)
    storage.setItem('k', '[1, "w1-a"]')
    expect(createWaitIdRecord('k', () => storage).has('w1-a')).toBe(true)
  })
})

describe('overlayTaskEvents', () => {
  const collected: Task = {
    id: 'a',
    host: '',
    agent: 'claude',
    state: 'busy',
    status_since: '2026-10-02T09:00:00Z',
    location: { kind: 'tmux', tmux_session: 's', attachable: true },
    labels: ['x'],
  }

  it('keeps the collected task over a wait marked Input given', () => {
    const live = new Map([['a', waiting('a', 'w1-a')]])
    expect(overlayTaskEvents([collected], live, new Set(['w1-a']))).toEqual([collected])
    expect(overlayTaskEvents([collected], live, new Set(['w1-b']))[0].state).toBe('wait')
  })

  it('takes the state, waiting_for, wait and status_since from the stream', () => {
    const live = new Map([['a', waiting('a', 'w1-a', { status_since: '2026-10-02T10:00:00Z' })]])
    const [task] = overlayTaskEvents([collected], live)
    expect(task).toMatchObject({
      state: 'wait',
      waiting_for: 'input needed',
      wait_signature: 'w1-a',
      status_since: '2026-10-02T10:00:00Z',
      labels: ['x'],
    })
  })

  it('does not present an observed wait ID as a wait signature', () => {
    const live = new Map([['a', waiting('a', 'e1-e0-4')]])
    expect(overlayTaskEvents([collected], live)[0].wait_signature).toBeUndefined()
  })

  it('clears the wait fields when the stream says the wait ended', () => {
    const before: Task = { ...collected, state: 'wait', waiting_for: 'x', wait_signature: 'w1-a' }
    const [task] = overlayTaskEvents([before], new Map([['a', view('a', { state: 'idle' })]]))
    expect(task.state).toBe('idle')
    expect(task.waiting_for).toBeUndefined()
    expect(task.wait_signature).toBeUndefined()
  })

  it('drops the collected status_since when the stream omits it', () => {
    const [task] = overlayTaskEvents([collected], new Map([['a', view('a', { state: 'unknown' })]]))
    expect(task.state).toBe('unknown')
    expect(task.status_since).toBeUndefined()
  })

  it('leaves a task the stream does not have as collected', () => {
    const stopped: Task = { ...collected, id: 's', state: 'stop' }
    const tasks = [collected, stopped]
    expect(overlayTaskEvents(tasks, new Map())).toBe(tasks)
    const overlaid = overlayTaskEvents(tasks, new Map([['s', view('s')]]))
    expect(overlaid[0]).toBe(collected)
    // The stream has it running, which is newer than the collection's stop.
    expect(overlaid[1].state).toBe('busy')
  })
})

describe('isWaitVisible', () => {
  const pane = { paneId: 'p', paneTitle: 'P', workspaceId: 'w', workspaceTitle: 'W' }
  const screen = {
    browserActive: true,
    layer: 'workspaces' as const,
    activeWorkspaceId: 'w',
    maximizedPaneId: null,
    dashboardTaskIds: new Set<string>(),
  }

  it.each([
    ['its pane is on screen', [pane], {}, true],
    ['its pane is the maximized one', [pane], { maximizedPaneId: 'p' }, true],
    ['the browser is not active', [pane], { browserActive: false }, false],
    ['its pane is in another workspace', [pane], { activeWorkspaceId: 'other' }, false],
    ['another pane is maximized over it', [pane], { maximizedPaneId: 'q' }, false],
    ['the dashboard covers its pane', [pane], { layer: 'tasks' as const }, false],
    ['the dashboard lists it', [pane], { layer: 'tasks' as const, dashboardTaskIds: new Set(['t']) }, true],
    ['it has no pane and the dashboard lists it', [], { layer: 'tasks' as const, dashboardTaskIds: new Set(['t']) }, true],
    ['it has no pane and the workspaces are shown', [], {}, false],
    ['the dashboard lists it but the browser is not active', [], { layer: 'tasks' as const, dashboardTaskIds: new Set(['t']), browserActive: false }, false],
    ['stale dashboard ids while the workspaces are shown', [], { dashboardTaskIds: new Set(['t']) }, false],
    // Two panes show its tmux session: it is seen if either is.
    ['one of its two panes is on screen', [{ ...pane, paneId: 'o', workspaceId: 'other' }, pane], {}, true],
    ['the other of its two panes is maximized', [pane, { ...pane, paneId: 'q' }], { maximizedPaneId: 'q' }, true],
    ['neither of its two panes is on screen', [pane, { ...pane, paneId: 'q' }], { activeWorkspaceId: 'other' }, false],
  ])('when %s: %s', (_name, panes, overrides, visible) => {
    expect(isWaitVisible('t', panes, { ...screen, ...overrides })).toBe(visible)
  })
})

describe('taskWaitNotification', () => {
  it('names the agent, the host and the directory, and not what the task waits for', () => {
    const note = taskWaitNotification(waiting('a', 'w1-a', { host: 'gpu', waiting_for: 'secret prompt text' }))
    expect(note.title).toBe('Agent waiting')
    expect(note.body).toBe('claude on gpu: project')
    expect(JSON.stringify(note)).not.toContain('secret')
  })

  it('calls the panemux host Local and leaves out a missing directory', () => {
    expect(taskWaitNotification(waiting('a', 'w1-a', { cwd: undefined })).body).toBe('claude on Local')
  })
})

describe('overlayAvailability', () => {
  const stopped: Task = {
    id: 's', host: '', agent: 'claude', session_id: 's1', cwd: '/workspace/user/project', state: 'stop',
    location: { kind: 'none', attachable: false },
    actions: { resume: { status: 'unknown', reason: 'not_probed' }, summary: { status: 'available' } },
  }

  it('copies the host availability into probe-derived resume actions', () => {
    const [task] = overlayAvailabilityActions([stopped], new Map([['', [
      { agent: 'claude', capability: 'resume', status: 'unavailable', reason: 'cli_missing', detail: 'claude is not on PATH' },
      { agent: 'codex', capability: 'resume', status: 'available' },
    ]]]))

    expect(task.actions?.resume).toEqual({ status: 'unavailable', reason: 'cli_missing', detail: 'claude is not on PATH' })
    expect(task.actions?.summary).toEqual({ status: 'available' })
  })

  it('keeps session-info failures and tasks without a newer answer unchanged', () => {
    const sessionMissing: Task = {
      ...stopped,
      actions: { resume: { status: 'unavailable', reason: 'session_info_missing', detail: 'no cwd' } },
    }
    const availability = new Map([['', [{ agent: 'claude', capability: 'resume', status: 'available' as const }]]])
    expect(overlayAvailabilityActions([sessionMissing], availability)[0]).toBe(sessionMissing)
    expect(overlayAvailabilityActions([stopped], new Map())[0]).toBe(stopped)
  })

  it('replaces host availability in the collected host list', () => {
    const hosts = [{ name: '', status: 'ok' as const, availability: [], host_tools: [] }]
    const availability = [{ agent: 'claude', capability: 'collect', status: 'degraded' as const }]
    expect(overlayHostAvailability(hosts, new Map([['', availability]]))[0].availability).toEqual(availability)
    expect(overlayHostAvailability(hosts, new Map())[0]).toBe(hosts[0])
  })
})
