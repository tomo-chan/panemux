import { act, renderHook, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useTasks } from './useTasks'
import { endStream, setStreamLive, touchTopicsFor } from '../utils/eventTopics'
// The event stream touching a topic, as useTaskEvents does on a frame.
function touch(topic: 'tasks' | 'sessions') {
  touchTopicsFor({ type: 'touch', epoch: 'e', seq: 1, topic })
}


const payload = {
  hosts: [{ name: '', status: 'ok', collected_at: '2026-09-25T12:00:00Z' }],
  tasks: [
    {
      id: 'local:claude:a',
      host: '',
      agent: 'claude',
      state: 'wait',
      location: { kind: 'tmux', tmux_session: 'task-a', attachable: true },
    },
  ],
}

function ok(body: unknown): Response {
  return { ok: true, status: 200, json: () => Promise.resolve(body) } as Response
}

function setVisibility(value: 'visible' | 'hidden') {
  Object.defineProperty(document, 'visibilityState', { configurable: true, value })
}

describe('useTasks', () => {
  beforeEach(() => setVisibility('visible'))

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('fetches tasks when enabled and records when it did', async () => {
    window.fetch = vi.fn().mockResolvedValue(ok(payload))

    const { result } = renderHook(() => useTasks(true))

    await waitFor(() => expect(result.current.data?.tasks).toHaveLength(1))
    expect(window.fetch).toHaveBeenCalledWith('/api/tasks')
    expect(result.current.error).toBeNull()
    expect(result.current.updatedAt).not.toBeNull()
  })

  it('does not fetch while disabled', () => {
    window.fetch = vi.fn()
    renderHook(() => useTasks(false))
    expect(window.fetch).not.toHaveBeenCalled()
  })

  it('polls while enabled and visible, and stops when disabled', async () => {
    vi.useFakeTimers()
    window.fetch = vi.fn().mockResolvedValue(ok(payload))

    const { rerender } = renderHook(({ enabled }) => useTasks(enabled), { initialProps: { enabled: true } })
    await act(async () => {})
    expect(window.fetch).toHaveBeenCalledTimes(1)

    await act(async () => {
      touch('tasks')
    })
    expect(window.fetch).toHaveBeenCalledTimes(2)

    rerender({ enabled: false })
    await act(async () => {
      touch('tasks'); touch('tasks'); touch('tasks')
    })
    expect(window.fetch).toHaveBeenCalledTimes(2)
  })

  // A record saved or a summary finished while a read is out may not be in
  // its answer, so a touch during the read is kept for one more read after it.
  it('reads once more after a touch that arrived during a read', async () => {
    let release: ((value: Response) => void) | undefined
    window.fetch = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockImplementationOnce(() => new Promise<Response>((resolve) => { release = resolve }))
      .mockResolvedValue(ok(payload))
    renderHook(() => useTasks(true))
    await act(async () => {})
    await act(async () => { touch('tasks') })
    expect(window.fetch).toHaveBeenCalledTimes(2)
    await act(async () => { touch('tasks'); touch('tasks') })
    expect(window.fetch).toHaveBeenCalledTimes(2)
    await act(async () => { release?.(ok(payload)) })
    await waitFor(() => expect(window.fetch).toHaveBeenCalledTimes(3))
  })

  it('pauses while the page is hidden', async () => {
    vi.useFakeTimers()
    window.fetch = vi.fn().mockResolvedValue(ok(payload))

    renderHook(() => useTasks(true))
    await act(async () => {})
    setVisibility('hidden')
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'))
    })
    await act(async () => {
      touch('tasks'); touch('tasks')
    })
    expect(window.fetch).toHaveBeenCalledTimes(1)

    setVisibility('visible')
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'))
    })
    expect(window.fetch).toHaveBeenCalledTimes(2)
  })

  it('keeps the last result and reports an error when a fetch fails', async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(ok(payload))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    fetchMock.mockResolvedValueOnce({ ok: false, status: 500 } as Response)
    await act(async () => {
      await result.current.refresh()
    })
    expect(result.current.error).toBe('HTTP 500')
    expect(result.current.data?.tasks).toHaveLength(1)

    fetchMock.mockResolvedValueOnce(ok({ hosts: [], tasks: [{ id: 'x' }] }))
    await act(async () => {
      await result.current.refresh()
    })
    expect(result.current.error).toMatch(/Unexpected response/)

    fetchMock.mockRejectedValueOnce(new Error('network down'))
    await act(async () => {
      await result.current.refresh()
    })
    expect(result.current.error).toBe('network down')

    fetchMock.mockResolvedValueOnce(ok(payload))
    await act(async () => {
      await result.current.refresh()
    })
    expect(result.current.error).toBeNull()
  })

  it('coalesces explicit refreshes made during an outstanding request and applies the new host list', async () => {
    let resolve: (value: Response) => void = () => {}
    const withHost = { ...payload, hosts: [...payload.hosts, { name: 'new-host', status: 'connecting' }] }
    window.fetch = vi.fn()
      .mockImplementationOnce(() => new Promise<Response>((r) => { resolve = r }))
      .mockResolvedValue(ok(withHost))
    const { result } = renderHook(() => useTasks(true))
    expect(result.current.loading).toBe(true)

    await act(async () => {
      void result.current.refresh()
      void result.current.refresh()
    })
    expect(window.fetch).toHaveBeenCalledTimes(1)

    await act(async () => {
      resolve(ok(payload))
    })
    expect(result.current.loading).toBe(false)
    expect(window.fetch).toHaveBeenCalledTimes(2)
    expect(result.current.data?.hosts.map((host) => host.name)).toContain('new-host')
  })

  it('reconnects a host and then refreshes', async () => {
    const fetchMock = vi.fn().mockResolvedValue(ok(payload))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())
    fetchMock.mockClear()

    fetchMock.mockResolvedValueOnce({ ok: true, status: 204 } as Response)
    await act(async () => {
      await result.current.reconnect('gpu box/1')
    })
    expect(fetchMock.mock.calls[0]).toEqual(['/api/tasks/hosts/gpu%20box%2F1/reconnect', { method: 'POST' }])
    expect(fetchMock.mock.calls[1]).toEqual(['/api/tasks'])
  })

  // efficacy:exempt unchanged by this branch; the new describe block after it falls inside its line range
  it('reports a failed reconnect', async () => {
    const fetchMock = vi.fn().mockResolvedValue(ok(payload))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    fetchMock.mockResolvedValueOnce({ ok: false, status: 404 } as Response)
    await act(async () => {
      await result.current.reconnect('gone')
    })
    expect(result.current.error).toBe('Reconnect gone failed: HTTP 404')
  })
})

describe('useTasks saveRecord', () => {
  const recordPayload = {
    hosts: [{ name: '', status: 'ok' }],
    tasks: [
      { ...payload.tasks[0], session_id: 's1' },
      { ...payload.tasks[0], id: 'local:claude:b', session_id: 's2' },
    ],
  }

  beforeEach(() => setVisibility('visible'))
  afterEach(() => vi.restoreAllMocks())

  async function loaded() {
    const hook = renderHook(() => useTasks(true))
    await waitFor(() => expect(hook.result.current.data?.tasks).toHaveLength(2))
    return hook
  }

  it('PUTs the record and applies the answer to the task at once', async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(ok(recordPayload)).mockResolvedValueOnce(
      ok({ host: '', agent: 'claude', session_id: 's1', done: true, labels: ['payment'] }),
    )
    window.fetch = fetchMock
    const { result } = await loaded()

    let error: string | null = 'unset'
    await act(async () => {
      error = await result.current.saveRecord(result.current.data!.tasks[0], { done: true, labels: ['payment '] })
    })

    expect(error).toBeNull()
    expect(fetchMock).toHaveBeenLastCalledWith('/api/tasks/records', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ host: '', agent: 'claude', session_id: 's1', done: true, labels: ['payment '] }),
    })
    expect(result.current.data!.tasks[0]).toMatchObject({ done: true, labels: ['payment'] })
    expect(result.current.data!.tasks[1].done).toBeUndefined()
  })

  // A label saved is a label used before (issue #310): it is offered at once,
  // not from the next poll. One no record holds any more goes with that poll.
  it('adds the saved labels to the labels used before', async () => {
    window.fetch = vi.fn().mockResolvedValueOnce(ok({ ...recordPayload, known_labels: ['api', 'payment'] }))
      .mockResolvedValueOnce(ok({ host: '', agent: 'claude', session_id: 's1', done: false, labels: ['Docs', 'payment'] }))
    const { result } = await loaded()

    await act(async () => {
      await result.current.saveRecord(result.current.data!.tasks[0], { done: false, labels: ['Docs', 'payment'] })
    })

    expect(result.current.data!.known_labels).toEqual(['api', 'Docs', 'payment'])
  })

  it('reports what the server refused, and changes nothing', async () => {
    window.fetch = vi.fn().mockResolvedValueOnce(ok(recordPayload)).mockResolvedValueOnce({
      ok: false,
      status: 400,
      text: () => Promise.resolve('invalid task record: label "x" is longer than 32 characters\n'),
    } as Response)
    const { result } = await loaded()

    let error: string | null = null
    await act(async () => {
      error = await result.current.saveRecord(result.current.data!.tasks[0], { done: false, labels: ['x'] })
    })

    expect(error).toBe('invalid task record: label "x" is longer than 32 characters')
    expect(result.current.data!.tasks[0].labels).toBeUndefined()
  })

  it('reports a network failure and an unexpected answer', async () => {
    window.fetch = vi.fn()
      .mockResolvedValueOnce(ok(recordPayload))
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(ok({ unexpected: true }))
    const { result } = await loaded()

    const errors: Array<string | null> = []
    await act(async () => {
      errors.push(await result.current.saveRecord(result.current.data!.tasks[0], { done: true, labels: [] }))
      errors.push(await result.current.saveRecord(result.current.data!.tasks[0], { done: true, labels: [] }))
    })

    expect(errors).toEqual(['offline', 'Unexpected response from /api/tasks/records'])
    expect(result.current.data!.tasks[0].done).toBeUndefined()
  })

  it('refuses a task without a session id without asking the server', async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(ok(recordPayload))
    window.fetch = fetchMock
    const { result } = await loaded()

    let error: string | null = null
    await act(async () => {
      error = await result.current.saveRecord({ ...result.current.data!.tasks[0], session_id: undefined },
        { done: true, labels: [] })
    })

    expect(error).toBe('This task has no session ID to record against')
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  // A collection that was already running when the record was saved read the
  // records before the save, so its answer would put the old record back.
  // efficacy:exempt unchanged by this branch; the new describe block after it falls inside its line range
  it('drops a collection that started before a save', async () => {
    let resolveSlow: (value: Response) => void = () => {}
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(recordPayload))
      .mockImplementationOnce(() => new Promise<Response>((resolve) => { resolveSlow = resolve }))
      .mockResolvedValueOnce(ok({ host: '', agent: 'claude', session_id: 's1', done: true, labels: [] }))
    window.fetch = fetchMock
    const { result } = await loaded()

    let pending: Promise<void> = Promise.resolve()
    act(() => {
      pending = result.current.refresh()
    })
    await act(async () => {
      await result.current.saveRecord(result.current.data!.tasks[0], { done: true, labels: [] })
    })
    await act(async () => {
      resolveSlow(ok(recordPayload))
      await pending
    })

    expect(result.current.data!.tasks[0].done).toBe(true)
  })
})

describe('useTasks launch and resume', () => {
  const launched = {
    id: 'local:claude:0f0e0d0c-0b0a-4908-8706-050403020100',
    session_id: '0f0e0d0c-0b0a-4908-8706-050403020100',
    tmux_session: 'task-0f0e0d0c',
  }
  const stopped = {
    ...payload.tasks[0],
    id: 'local:claude:5d7e3a90-1b2c-4d3e-8f40-51627384a5b6',
    session_id: '5d7e3a90-1b2c-4d3e-8f40-51627384a5b6',
    state: 'stop',
    location: { kind: 'none', attachable: false },
  }
  const refused = (status: number, text: string) =>
    ({ ok: false, status, text: () => Promise.resolve(text) }) as Response

  beforeEach(() => setVisibility('visible'))
  afterEach(() => vi.restoreAllMocks())

  // efficacy:exempt only the input's new agent field changed; a claude launch sent agent claude before this branch too
  it('POSTs a new task, answers with what was started, and collects again', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce({ ...ok({ ...launched, labels: ['payment'] }), status: 201 } as Response)
      .mockResolvedValueOnce(ok(payload))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    let outcome: Awaited<ReturnType<typeof result.current.launch>> | null = null
    await act(async () => {
      outcome = await result.current.launch({
        host: 'build-box', agent: 'claude', cwd: '/workspace/user/project', prompt: 'go', labels: ['payment'],
      })
    })

    expect(outcome).toEqual({ ok: true, launched: { ...launched, labels: ['payment'] } })
    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/tasks', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ host: 'build-box', agent: 'claude', cwd: '/workspace/user/project', prompt: 'go', labels: ['payment'] }),
    })
    expect(fetchMock).toHaveBeenNthCalledWith(3, '/api/tasks')
  })

  // With the stream live the launch's own touch reads the list, so the tab
  // that launched does not read it a second time.
  it('leaves the read after a launch to the touch while the stream is live', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce({ ...ok({ ...launched, labels: [] }), status: 201 } as Response)
      .mockResolvedValueOnce(ok(payload))
    window.fetch = fetchMock
    setStreamLive(true)
    try {
      const { result } = renderHook(() => useTasks(true))
      await waitFor(() => expect(result.current.data).not.toBeNull())
      await act(async () => {
        await result.current.launch({ host: '', agent: 'claude', cwd: '/w', prompt: 'go', labels: [] })
      })
      expect(fetchMock).toHaveBeenCalledTimes(2)

      await act(async () => { touch('tasks') })
      await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(3))
      expect(fetchMock).toHaveBeenLastCalledWith('/api/tasks')
    } finally {
      endStream()
    }
  })

  // efficacy:exempt only the input's new agent field changed; a claude launch sent agent claude before this branch too
  it('reports a refused launch, a network failure and an unexpected answer, without collecting', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce(refused(409, 'the working directory does not exist on the host\n'))
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce(ok({ unexpected: true }))
      .mockResolvedValueOnce(refused(502, ''))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    const outcomes: unknown[] = []
    await act(async () => {
      for (let i = 0; i < 4; i++) {
        outcomes.push(await result.current.launch({ host: '', agent: 'claude', cwd: '/w', prompt: 'go', labels: [] }))
      }
    })

    expect(outcomes).toEqual([
      { ok: false, error: 'the working directory does not exist on the host' },
      { ok: false, error: 'offline' },
      { ok: false, error: 'Unexpected response from /api/tasks' },
      { ok: false, error: 'HTTP 502' },
    ])
    expect(fetchMock).toHaveBeenCalledTimes(5)
  })

  it('POSTs a resume for a stopped task and collects again', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok({ ...payload, tasks: [stopped] }))
      .mockResolvedValueOnce(ok({ ...launched, id: stopped.id, session_id: stopped.session_id, tmux_session: 'task-5d7e3a90' }))
      .mockResolvedValueOnce(ok(payload))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    let outcome: unknown = null
    await act(async () => {
      outcome = await result.current.resume(result.current.data!.tasks[0])
    })

    expect(outcome).toEqual({
      ok: true,
      launched: { id: stopped.id, session_id: stopped.session_id, tmux_session: 'task-5d7e3a90' },
    })
    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/tasks/resume', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ host: '', agent: 'claude', session_id: stopped.session_id }),
    })
    expect(fetchMock).toHaveBeenNthCalledWith(3, '/api/tasks')
  })

  it('starts a codex task, whose answer names only its tmux session and the labels held for it', async () => {
    const answer = { tmux_session: 'task-0a1b2c3d', pending_labels: ['payment'] }
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce({ ...ok(answer), status: 201 } as Response)
      .mockResolvedValueOnce(ok(payload))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    let outcome: unknown = null
    await act(async () => {
      outcome = await result.current.launch({ host: '', agent: 'codex', cwd: '/w', prompt: 'go', labels: ['payment'] })
    })

    expect(outcome).toEqual({ ok: true, launched: answer })
    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/tasks', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ host: '', agent: 'codex', cwd: '/w', prompt: 'go', labels: ['payment'] }),
    })
  })

  it('resumes a codex task as codex', async () => {
    const codexStopped = { ...stopped, id: 'local:codex:' + stopped.session_id, agent: 'codex' }
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok({ ...payload, tasks: [codexStopped] }))
      .mockResolvedValueOnce(ok({ id: codexStopped.id, session_id: stopped.session_id, tmux_session: 'task-51627384' }))
      .mockResolvedValueOnce(ok(payload))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    await act(async () => {
      await result.current.resume(result.current.data!.tasks[0])
    })

    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/tasks/resume', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ host: '', agent: 'codex', session_id: stopped.session_id }),
    })
  })

  it('refuses to resume a task without a session id, and reports a refused resume', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce(refused(409, "a tmux session with the task's name already exists on the host"))
      .mockResolvedValueOnce(ok({ id: '' }))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    const outcomes: unknown[] = []
    await act(async () => {
      outcomes.push(await result.current.resume(payload.tasks[0] as never))
      outcomes.push(await result.current.resume(stopped as never))
      outcomes.push(await result.current.resume(stopped as never))
    })

    expect(outcomes).toEqual([
      { ok: false, error: 'This task has no session ID to resume' },
      { ok: false, error: "a tmux session with the task's name already exists on the host" },
      { ok: false, error: 'Unexpected response from /api/tasks/resume' },
    ])
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })
})

describe('useTasks collection after a launch', () => {
  beforeEach(() => setVisibility('visible'))
  afterEach(() => vi.restoreAllMocks())

  // A collection already running when a task was started began before the
  // task existed, so the launch's own collection runs once it finishes rather
  // than being dropped until the next poll.
  // efficacy:exempt unchanged by this branch; the new describe block after it falls inside its line range
  it('collects again after a collection that was in flight when the task started', async () => {
    let resolveSlow: (value: Response) => void = () => {}
    const withTask = { ...payload, tasks: [...payload.tasks, { ...payload.tasks[0], id: 'local:claude:new' }] }
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockImplementationOnce(() => new Promise<Response>((resolve) => { resolveSlow = resolve }))
      .mockResolvedValueOnce({ ...ok({ id: 'local:claude:new', session_id: 'new', tmux_session: 'task-new' }), status: 201 } as Response)
      .mockResolvedValueOnce(ok(withTask))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    let slow: Promise<void> = Promise.resolve()
    act(() => {
      slow = result.current.refresh()
    })
    let launching: Promise<unknown> = Promise.resolve()
    await act(async () => {
      launching = result.current.launch({ host: '', agent: 'claude', cwd: '/w', prompt: 'go', labels: [] })
      await Promise.resolve()
    })
    await act(async () => {
      resolveSlow(ok(payload))
      await slow
      await launching
    })

    await waitFor(() => expect(result.current.data!.tasks.map((t) => t.id)).toContain('local:claude:new'))
    expect(fetchMock).toHaveBeenCalledTimes(4)
  })
})

describe('useTasks requestSummary', () => {
  const stopped = {
    ...payload.tasks[0],
    id: 'local:claude:stopped-s',
    session_id: 'stopped-s',
    state: 'stop',
    location: { kind: 'none', attachable: false },
  }
  const refused = (status: number, text: string) =>
    ({ ok: false, status, text: () => Promise.resolve(text) }) as Response

  beforeEach(() => setVisibility('visible'))
  afterEach(() => vi.restoreAllMocks())

  it.each(['claude', 'codex'])('POSTs the %s summary identity without collecting', async (agent) => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok({ ...payload, tasks: [{ ...stopped, agent }], summaries_enabled: true }))
      .mockResolvedValueOnce({ ...ok({ state: 'pending' }), status: 202 } as Response)
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    let failure: string | null = 'not called'
    await act(async () => {
      failure = await result.current.requestSummary(result.current.data!.tasks[0])
    })

    expect(failure).toBeNull()
    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/tasks/summary', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ host: '', agent, session_id: 'stopped-s' }),
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(result.current.data!.tasks[0].summary).toEqual({ state: 'pending' })
  })

  it('reports a refusal, a network failure and an unexpected answer', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok({ ...payload, tasks: [stopped] }))
      .mockResolvedValueOnce(refused(409, 'task summaries are disabled (task_dashboard.summary.enabled)\n'))
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce({ ...ok({ state: 'finished' }), status: 202 } as Response)
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())
    const task = result.current.data!.tasks[0]

    const outcomes: (string | null)[] = []
    await act(async () => {
      outcomes.push(await result.current.requestSummary(task))
      outcomes.push(await result.current.requestSummary(task))
      outcomes.push(await result.current.requestSummary(task))
    })
    expect(outcomes).toEqual([
      'task summaries are disabled (task_dashboard.summary.enabled)',
      'offline',
      'Unexpected response from /api/tasks/summary',
    ])
    expect(result.current.data!.tasks[0].summary).toBeUndefined()
  })

  // efficacy:exempt unchanged by the Type in pane branch (issue #284) — the red-check maps the
  // describe block appended below this one onto this test.
  it('refuses to summarize a task without a session id without asking the server', async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(ok(payload))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    let failure: string | null = null
    await act(async () => {
      failure = await result.current.requestSummary(result.current.data!.tasks[0])
    })
    expect(failure).toBe('This task has no session ID to summarize')
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })
})

describe('useTasks attach and detach (issue #284)', () => {
  beforeEach(() => setVisibility('visible'))
  afterEach(() => vi.restoreAllMocks())

  const refused = (status: number, text: string) =>
    ({ ok: false, status, text: () => Promise.resolve(text) }) as Response
  const attach = { session_id: 'board-0123456789abcdef', tmux_session: 'task-a' }

  it('POSTs the task ID to open the board attach, and collects nothing more', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce({ ...ok(attach), status: 201 } as Response)
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    let outcome: unknown = null
    await act(async () => {
      outcome = await result.current.attach(result.current.data!.tasks[0])
    })

    expect(outcome).toEqual({ ok: true, launched: attach })
    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/tasks/attach', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: 'local:claude:a' }),
    })
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it('reports a refused attach, and an answer that is not an attach', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce(refused(409, 'the task is not in a tmux session'))
      .mockResolvedValueOnce(ok({ session_id: 'p-1', tmux_session: 'task-a' }))
      .mockRejectedValueOnce(new Error('offline'))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    const outcomes: unknown[] = []
    await act(async () => {
      for (let i = 0; i < 3; i++) outcomes.push(await result.current.attach(payload.tasks[0] as never))
    })

    expect(outcomes).toEqual([
      { ok: false, error: 'the task is not in a tmux session' },
      { ok: false, error: 'Unexpected response from /api/tasks/attach' },
      { ok: false, error: 'offline' },
    ])
  })

  // efficacy:exempt unchanged by this branch; the red-check maps the blank line before the
  // describe block appended below this one onto this test.
  it('DELETEs the attach by its session ID, swallowing a failure', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce({ ok: true, status: 204 } as Response)
      .mockRejectedValueOnce(new Error('offline'))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    await act(async () => {
      await result.current.detach('board-0123456789abcdef')
      await result.current.detach('board-../x')
    })

    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/tasks/attach/board-0123456789abcdef', { method: 'DELETE', keepalive: true })
    expect(fetchMock).toHaveBeenNthCalledWith(3, '/api/tasks/attach/board-..%2Fx', { method: 'DELETE', keepalive: true })
  })
})

describe('useTasks host terminals (issue #314)', () => {
  beforeEach(() => setVisibility('visible'))
  afterEach(() => vi.restoreAllMocks())

  const refused = (status: number, text: string) =>
    ({ ok: false, status, text: () => Promise.resolve(text) }) as Response
  const post = (body: unknown) => ({
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })

  it('asks the server for a host tmux session name, refusing a name the guard would not take', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce(ok({ tmux_session: 'gpu-box-0123abcd' }))
      .mockResolvedValueOnce(ok({ tmux_session: 'gpu box;x' }))
      .mockResolvedValueOnce(refused(400, 'connection "x" is not in ssh_connections'))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    const outcomes: unknown[] = []
    await act(async () => {
      for (let i = 0; i < 3; i++) outcomes.push(await result.current.hostSessionName('gpu-box'))
    })

    expect(outcomes).toEqual([
      { ok: true, launched: { tmux_session: 'gpu-box-0123abcd' } },
      { ok: false, error: 'Unexpected response from /api/hosts/session-name' },
      { ok: false, error: 'connection "x" is not in ssh_connections' },
    ])
    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/hosts/session-name', post({ connection: 'gpu-box' }))
  })

  it("reads and installs a host's codex hook, refusing an unknown status (issue #396)", async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce(ok({ status: 'missing' }))
      .mockResolvedValueOnce(ok({ status: 'trusted' }))
      .mockResolvedValueOnce(ok({ status: 'installed' }))
      .mockResolvedValueOnce(refused(502, '~/.codex/hooks.json is not valid JSON'))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    const outcomes: unknown[] = []
    await act(async () => {
      outcomes.push(await result.current.codexHook(''))
      outcomes.push(await result.current.codexHook('gpu box'))
      outcomes.push(await result.current.installCodexHook('gpu-box'))
      outcomes.push(await result.current.installCodexHook(''))
    })

    expect(outcomes).toEqual([
      { ok: true, launched: { status: 'missing' } },
      { ok: false, error: 'Unexpected response from /api/tasks/codex-hook?host=gpu%20box' },
      { ok: true, launched: { status: 'installed' } },
      { ok: false, error: '~/.codex/hooks.json is not valid JSON' },
    ])
    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/tasks/codex-hook?host=', undefined)
    expect(fetchMock).toHaveBeenNthCalledWith(4, '/api/tasks/codex-hook', post({ host: 'gpu-box' }))
  })

  it("turns updating a host's codex hook by itself on and off (issue #402)", async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce(ok({ auto_update: true }))
      .mockResolvedValueOnce(refused(500, 'parsing codex hook settings file'))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    const outcomes: unknown[] = []
    await act(async () => {
      outcomes.push(await result.current.setCodexHookAuto('gpu-box', true))
      outcomes.push(await result.current.setCodexHookAuto('', false))
    })

    expect(outcomes).toEqual([
      { ok: true, launched: { auto_update: true } },
      { ok: false, error: 'parsing codex hook settings file' },
    ])
    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/tasks/codex-hook/auto-update', post({ host: 'gpu-box', enabled: true }))
    expect(fetchMock).toHaveBeenNthCalledWith(3, '/api/tasks/codex-hook/auto-update', post({ host: '', enabled: false }))
  })

  async function opensAHostTerminal(
    type: 'ssh' | 'ssh_tmux',
    tmuxSession: string | undefined,
    body: Record<string, string>,
    answered: string,
  ) {
    const terminal = { session_id: 'board-0123456789abcdef', tmux_session: answered }
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce({ ...ok(terminal), status: 201 } as Response)
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    let outcome: unknown = null
    await act(async () => {
      outcome = await result.current.hostTerminal('gpu-box', type, tmuxSession)
    })

    expect(outcome).toEqual({ ok: true, launched: terminal })
    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/hosts/terminal', post(body))
    expect(fetchMock).toHaveBeenCalledTimes(2)
  }

  // Two literal cases rather than it.each, so the red-check can name them
  // from the source and keep the exemption on the case above this block.
  it('opens a ssh host terminal', async () => {
    await opensAHostTerminal('ssh', undefined, { connection: 'gpu-box', type: 'ssh' }, '')
  })

  it('opens a ssh_tmux host terminal', async () => {
    await opensAHostTerminal(
      'ssh_tmux',
      'gpu-box-0123abcd',
      { connection: 'gpu-box', type: 'ssh_tmux', tmux_session: 'gpu-box-0123abcd' },
      'gpu-box-0123abcd',
    )
  })

  it('reports a refused host terminal, and an answer that is not one', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce(refused(400, 'connection is required'))
      .mockResolvedValueOnce(ok({ session_id: 'p-1', tmux_session: '' }))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    const outcomes: unknown[] = []
    await act(async () => {
      for (let i = 0; i < 2; i++) outcomes.push(await result.current.hostTerminal('gpu-box', 'ssh'))
    })

    expect(outcomes).toEqual([
      { ok: false, error: 'connection is required' },
      { ok: false, error: 'Unexpected response from /api/hosts/terminal' },
    ])
  })

  //efficacy:exempt unchanged by #384: the inputGiven describe block after it falls inside its line range
  it('DELETEs a host terminal by its session ID, swallowing a failure', async () => {
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(ok(payload))
      .mockResolvedValueOnce({ ok: true, status: 204 } as Response)
      .mockRejectedValueOnce(new Error('offline'))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())

    await act(async () => {
      await result.current.closeHostTerminal('board-0123456789abcdef')
      await result.current.closeHostTerminal('board-../x')
    })

    expect(fetchMock).toHaveBeenNthCalledWith(2, '/api/hosts/terminal/board-0123456789abcdef', { method: 'DELETE', keepalive: true })
    expect(fetchMock).toHaveBeenNthCalledWith(3, '/api/hosts/terminal/board-..%2Fx', { method: 'DELETE', keepalive: true })
  })
})

describe('useTasks inputGiven', () => {
  const waiting = { ...payload.tasks[0], agent: 'codex', state: 'wait', wait_signature: 'w1-abc' }

  beforeEach(() => setVisibility('visible'))
  afterEach(() => vi.restoreAllMocks())

  it('POSTs the wait signature and then collects again', async () => {
    const fetchMock = vi.fn().mockResolvedValue(ok({ ...payload, tasks: [waiting] }))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())
    fetchMock.mockClear()

    fetchMock.mockResolvedValueOnce({ ok: true, status: 204 } as Response)
    let failure: string | null = 'not called'
    await act(async () => {
      failure = await result.current.inputGiven(result.current.data!.tasks[0])
    })

    expect(failure).toBeNull()
    expect(result.current.inputGivenWaits).toEqual(new Set(['w1-abc']))
    expect(fetchMock.mock.calls[0]).toEqual(['/api/tasks/input-given', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ wait_signature: 'w1-abc', host: '' }),
    }])
    expect(fetchMock.mock.calls[1]).toEqual(['/api/tasks'])
  })

  it('reports why it was refused, and a task with no wait signature', async () => {
    const fetchMock = vi.fn().mockResolvedValue(ok({ ...payload, tasks: [waiting] }))
    window.fetch = fetchMock
    const { result } = renderHook(() => useTasks(true))
    await waitFor(() => expect(result.current.data).not.toBeNull())
    fetchMock.mockClear()

    fetchMock.mockResolvedValueOnce({ ok: false, status: 400, text: () => Promise.resolve('no wait signature\n') } as Response)
    const outcomes: (string | null)[] = []
    await act(async () => {
      outcomes.push(await result.current.inputGiven(result.current.data!.tasks[0]))
      outcomes.push(await result.current.inputGiven({ ...result.current.data!.tasks[0], wait_signature: undefined }))
    })
    fetchMock.mockRejectedValueOnce(new Error('offline'))
    await act(async () => {
      outcomes.push(await result.current.inputGiven(result.current.data!.tasks[0]))
    })
    fetchMock.mockResolvedValueOnce({ ok: false, status: 500, text: () => Promise.resolve('') } as Response)
    await act(async () => {
      outcomes.push(await result.current.inputGiven(result.current.data!.tasks[0]))
    })

    expect(outcomes).toEqual(['no wait signature', 'This task is not waiting', 'offline', 'HTTP 500'])
    expect(result.current.inputGivenWaits).toEqual(new Set())
    expect(fetchMock).toHaveBeenCalledTimes(3)
  })
})

it('requests a fresh observation only for explicit Refresh', async()=>{
 window.fetch=vi.fn().mockResolvedValue(ok(payload))
 const hook=renderHook(()=>useTasks(true))
 await waitFor(()=>expect(hook.result.current.data).not.toBeNull())
 await act(async()=>{await hook.result.current.refresh()})
 expect(window.fetch).toHaveBeenLastCalledWith('/api/tasks?refresh=1')
})
