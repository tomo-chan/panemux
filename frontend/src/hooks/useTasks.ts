import { isStreamLive, onTopic } from '../utils/eventTopics'
import { usePageVisibility } from './usePageVisibility'
import { useCallback, useEffect, useRef, useState } from 'react'
import {
  Task,
  TaskAttach,
  TaskAttachSchema,
  HostSessionName,
  HostSessionNameSchema,
  CodexHook,
  CodexHookAuto,
  CodexHookAutoSchema,
  CodexHookSchema,
  HostTerminal,
  HostTerminalSchema,
  TaskLaunched,
  TaskLaunchedSchema,
  TaskLaunchResponse,
  TaskLaunchResponseSchema,
  TaskRecordSchema,
  TasksResponse,
  TasksResponseSchema,
  TaskSummarySchema,
} from '../schemas'
import { mergeKnownLabels } from '../utils/labelSuggestions'
import { applyTaskRecord } from '../utils/taskBoard'
import { postInputGiven } from '../utils/inputGiven'
import { apiFetch } from '../utils/auth'


/** A new task: where it runs, which agent, and its first instruction and labels. */
export interface TaskLaunchInput {
  /** The ssh_connections key, or '' for the panemux host. */
  host: string
  /** A registered agent that declares launch (agents[].id). */
  agent: string
  cwd: string
  prompt: string
  labels: string[]
}

/** What starting or resuming a task came to: the task, or why not. */
export type TaskActionResult<T> = { ok: true; launched: T } | { ok: false; error: string }

export interface TasksState {
  data: TasksResponse | null
  error: string | null
  loading: boolean
  /** When the last successful response arrived (ms since epoch). */
  updatedAt: number | null
  refresh: () => Promise<void>
  reconnect: (host: string) => Promise<void>
  /**
   * Replaces what is recorded about a task — done and its labels — and
   * applies the server's answer at once. Resolves to why it failed, or null.
   */
  saveRecord: (task: Task, record: { done: boolean; labels: string[] }) => Promise<string | null>
  /**
   * Starts a task of a launch-capable agent in a tmux session of its own on
   * its host, without a pane (issues #257 and #264), then collects again.
   */
  launch: (input: TaskLaunchInput) => Promise<TaskActionResult<TaskLaunchResponse>>
  /** Resumes a stopped task through its agent's resume adapter, then collects again. */
  resume: (task: Task) => Promise<TaskActionResult<TaskLaunched>>
  /**
   * Asks the server to summarize a task (issue #258) and shows where its
   * summary stands at once; the summary itself arrives with the read its
   * finishing touch starts.
   * Resolves to why it failed, or null.
   */
  requestSummary: (task: Task) => Promise<string | null>
  /**
   * Marks the codex permission request a task waits on as answered (issue
   * #384), then collects again. Resolves to why it failed, or null.
   */
  inputGiven: (task: Task) => Promise<string | null>
  /**
   * The wait signatures marked Input given in this tab, which the live task
   * events must not show as waits again before the stream publishes the
   * change.
   */
  inputGivenWaits?: ReadonlySet<string>
  /**
   * Opens the board's temporary tmux client on a task's running tmux session
   * (issue #283), for the Type in pane popup (issue #284). Collects nothing:
   * attaching changes no task.
   */
  attach: (task: Task) => Promise<TaskActionResult<TaskAttach>>
  /**
   * Ends a board attach. Only that tmux client ends; the session and the
   * agent keep running. A failure is not reported: the server destroys an
   * attach nobody reads after a grace period anyway. The request is
   * keepalive, so it is still sent when the page is going away.
   */
  detach: (sessionId: string) => Promise<void>
  /**
   * Asks the server for a new tmux session name for an ssh_tmux terminal on
   * host (issue #314). The server generates it for both Open and Type in pane.
   */
  hostSessionName: (host: string) => Promise<TaskActionResult<HostSessionName>>
  /**
   * Opens a host terminal for the Type in pane popup (issue #314): a new one
   * on every call, never in the layout. tmuxSession names the ssh_tmux
   * session, from hostSessionName.
   */
  hostTerminal: (host: string, type: HostTerminalType, tmuxSession?: string) => Promise<TaskActionResult<HostTerminal>>
  /** Whether host's codex has panemux's permission hook (issue #396). */
  codexHook: (host: string) => Promise<TaskActionResult<CodexHook>>
  /** Installs or updates host's codex permission hook, answering the status read back. */
  installCodexHook: (host: string) => Promise<TaskActionResult<CodexHook>>
  /** Turns updating host's codex permission hook by itself on or off (issue #402). */
  setCodexHookAuto: (host: string, enabled: boolean) => Promise<TaskActionResult<CodexHookAuto>>
  /**
   * Ends a host terminal. An ssh terminal logs out; an ssh_tmux one ends only
   * its tmux client. A failure is not reported, as with detach.
   */
  closeHostTerminal: (sessionId: string) => Promise<void>
}

export type HostTerminalType = 'ssh' | 'ssh_tmux'

// postTaskAction POSTs body to path and parses the answer with schema. A
// refusal comes back as the server's own reason.
export function postTaskAction<T>(path: string, body: unknown, schema: ResponseSchema<T>): Promise<TaskActionResult<T>> {
  return requestTaskAction(
    path,
    { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) },
    schema,
  )
}

type ResponseSchema<T> = { safeParse: (value: unknown) => { success: true; data: T } | { success: false } }

export async function requestTaskAction<T>(
  path: string,
  init: RequestInit | undefined,
  schema: ResponseSchema<T>,
): Promise<TaskActionResult<T>> {
  try {
    const res = await apiFetch(path, init)
    if (!res.ok) {
      const reason = (await res.text()).trim()
      return { ok: false, error: reason || `HTTP ${res.status}` }
    }
    const parsed = schema.safeParse(await res.json())
    if (!parsed.success) return { ok: false, error: `Unexpected response from ${path}` }
    return { ok: true, launched: parsed.data }
  } catch (err) {
    return { ok: false, error: err instanceof Error ? err.message : `Request to ${path} failed` }
  }
}

export function useTasks(enabled: boolean): TasksState {
  const [data, setData] = useState<TasksResponse | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(false)
  const [updatedAt, setUpdatedAt] = useState<number | null>(null)
  const isVisible = usePageVisibility()
  const inFlight = useRef(false)
  // Counts record saves. A collection that was running when a save landed
  // read the records before it, so its answer is dropped rather than allowed
  // to put the old record back; the save's touch starts the read that brings
  // the new one.
  const recordSaves = useRef(0)
  // Coalesces explicit refreshes and mutations while a collection is running.
  // That collection began before the task existed, so another one runs as
  // soon as it finishes instead of the task waiting for a later read.
  const collectAgain = useRef<'read' | 'refresh' | null>(null)

  const refresh = useCallback(async (force = false) => {
    if (inFlight.current) return
    inFlight.current = true
    setLoading(true)
    const savesAtStart = recordSaves.current
    try {
      const res = await apiFetch('/api/tasks' + (force ? '?refresh=1' : ''))
      if (!res.ok) {
        setError(`HTTP ${res.status}`)
        return
      }
      const parsed = TasksResponseSchema.safeParse(await res.json())
      if (!parsed.success) {
        setError('Unexpected response from /api/tasks')
        return
      }
      if (savesAtStart !== recordSaves.current) return
      setData(parsed.data)
      setError(null)
      setUpdatedAt(Date.now())
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to load tasks')
    } finally {
      inFlight.current = false
      setLoading(false)
      if (collectAgain.current) {
        const again = collectAgain.current
        collectAgain.current = null
        void refresh(again === 'refresh')
      }
    }
  }, [])

  const refreshAfterAction = useCallback(async (force = false) => {
    if (inFlight.current) {
      if (force || collectAgain.current !== 'refresh') collectAgain.current = force ? 'refresh' : 'read'
      return
    }
    await refresh(force)
  }, [refresh])

  // After a change whose route touches the task list: with the stream live
  // that touch reads the list, so reading here too would read it twice.
  const readAfterChange = useCallback(async () => {
    if (!isStreamLive()) await refreshAfterAction()
  }, [refreshAfterAction])

  const reconnect = useCallback(async (host: string) => {
    try {
      const res = await apiFetch(`/api/tasks/hosts/${encodeURIComponent(host)}/reconnect`, { method: 'POST' })
      if (!res.ok) {
        setError(`Reconnect ${host} failed: HTTP ${res.status}`)
        return
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : `Reconnect ${host} failed`)
      return
    }
    await readAfterChange()
  }, [readAfterChange])

  const saveRecord = useCallback(async (task: Task, record: { done: boolean; labels: string[] }) => {
    if (!task.session_id) return 'This task has no session ID to record against'
    try {
      const res = await apiFetch('/api/tasks/records', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          host: task.host,
          agent: task.agent,
          session_id: task.session_id,
          done: record.done,
          labels: record.labels,
        }),
      })
      if (!res.ok) {
        const reason = (await res.text()).trim()
        return reason || `HTTP ${res.status}`
      }
      const parsed = TaskRecordSchema.safeParse(await res.json())
      if (!parsed.success) return 'Unexpected response from /api/tasks/records'
      recordSaves.current += 1
      setData((current) =>
        current
          ? {
              ...current,
              tasks: applyTaskRecord(current.tasks, parsed.data),
              known_labels: mergeKnownLabels(current.known_labels ?? [], parsed.data.labels),
            }
          : current,
      )
      return null
    } catch (err) {
      return err instanceof Error ? err.message : 'Failed to save the task record'
    }
  }, [])

  const launch = useCallback(async (input: TaskLaunchInput) => {
    const result = await postTaskAction(
      '/api/tasks',
      { host: input.host, agent: input.agent, cwd: input.cwd, prompt: input.prompt, labels: input.labels },
      TaskLaunchResponseSchema,
    )
    if (result.ok) await readAfterChange()
    return result
  }, [readAfterChange])

  const resume = useCallback(async (task: Task): Promise<TaskActionResult<TaskLaunched>> => {
    if (!task.session_id) return { ok: false, error: 'This task has no session ID to resume' }
    const result = await postTaskAction(
      '/api/tasks/resume',
      { host: task.host, agent: task.agent, session_id: task.session_id },
      TaskLaunchedSchema,
    )
    if (result.ok) await readAfterChange()
    return result
  }, [readAfterChange])

  const requestSummary = useCallback(async (task: Task) => {
    if (!task.session_id) return 'This task has no session ID to summarize'
    const result = await postTaskAction(
      '/api/tasks/summary',
      { host: task.host, agent: task.agent, session_id: task.session_id },
      TaskSummarySchema,
    )
    if (!result.ok) return result.error
    const summary = result.launched
    setData((current) =>
      current
        ? { ...current, tasks: current.tasks.map((t) => (t.id === task.id ? { ...t, summary } : t)) }
        : current,
    )
    return null
  }, [])

  const [inputGivenWaits, setInputGivenWaits] = useState<ReadonlySet<string>>(() => new Set())
  const inputGiven = useCallback(async (task: Task) => {
    const signature = task.wait_signature
    if (!signature) return 'This task is not waiting'
    const failure = await postInputGiven(signature, task.host)
    if (failure) return failure
    setInputGivenWaits((current) => new Set(current).add(signature))
    await readAfterChange()
    return null
  }, [readAfterChange])

  const attach = useCallback(
    (task: Task) => postTaskAction('/api/tasks/attach', { id: task.id }, TaskAttachSchema),
    [],
  )

  const detach = useCallback(async (sessionId: string) => {
    try {
      await apiFetch(`/api/tasks/attach/${encodeURIComponent(sessionId)}`, { method: 'DELETE', keepalive: true })
    } catch {
      // See TasksState.detach.
    }
  }, [])

  const hostSessionName = useCallback(
    (host: string) => postTaskAction('/api/hosts/session-name', { connection: host }, HostSessionNameSchema),
    [],
  )

  const hostTerminal = useCallback(
    (host: string, type: HostTerminalType, tmuxSession?: string) =>
      postTaskAction(
        '/api/hosts/terminal',
        tmuxSession === undefined ? { connection: host, type } : { connection: host, type, tmux_session: tmuxSession },
        HostTerminalSchema,
      ),
    [],
  )

  const codexHook = useCallback(
    (host: string) =>
      requestTaskAction(`/api/tasks/codex-hook?host=${encodeURIComponent(host)}`, undefined, CodexHookSchema),
    [],
  )

  const installCodexHook = useCallback(
    (host: string) => postTaskAction('/api/tasks/codex-hook', { host }, CodexHookSchema),
    [],
  )

  const setCodexHookAuto = useCallback(
    (host: string, enabled: boolean) =>
      postTaskAction('/api/tasks/codex-hook/auto-update', { host, enabled }, CodexHookAutoSchema),
    [],
  )

  const closeHostTerminal = useCallback(async (sessionId: string) => {
    try {
      await apiFetch(`/api/hosts/terminal/${encodeURIComponent(sessionId)}`, { method: 'DELETE', keepalive: true })
    } catch {
      // See TasksState.closeHostTerminal.
    }
  }, [])



  // Read once when shown, then again whenever the event stream touches the
  // task list, instead of on a timer.
  useEffect(() => {
    if (!enabled || !isVisible) return
    void refresh()
    // A touch during a read is kept for one more read after it.
    return onTopic('tasks', () => { void refreshAfterAction() })
  }, [enabled, isVisible, refresh, refreshAfterAction])

  return {
    data,
    error,
    loading,
    updatedAt,
    refresh: () => refreshAfterAction(true),
    reconnect,
    saveRecord,
    launch,
    resume,
    requestSummary,
    inputGiven,
    inputGivenWaits,
    attach,
    detach,
    hostSessionName,
    hostTerminal,
    closeHostTerminal,
    codexHook,
    installCodexHook,
    setCodexHookAuto,
  }
}
