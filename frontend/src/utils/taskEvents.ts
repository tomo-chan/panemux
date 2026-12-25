import { EventTopicSchema, TaskEventFrameSchema, TaskEventPositionSchema, type AgentAvailability, type Task, type TaskEventFrame, type TaskEventHost, type TaskEventHostTool, type TaskEventTask, type TaskHost } from '../schemas'
import { hostLabel, isPermissionWait, type TaskPaneRef } from './taskBoard'

// The browser's side of the task event stream (issue #279,
// docs/backend/tasks/events.md#receiver). Everything here is pure: the hook
// that owns the connection feeds frames through it, and the dashboard, the
// pane and workspace attention and the browser notifications are projections
// of what it returns.

/** What a tab holds of the stream: as of the last frame it applied. */
export interface TaskEventStore {
  epoch: string
  seq: number
  tasks: ReadonlyMap<string, TaskEventTask>
  hosts: ReadonlyMap<string, TaskEventHost>
  /** Each host's latest availability answer, by host name. */
  availability: ReadonlyMap<string, AgentAvailability[]>
  /** Each tool's latest answer, keyed by hostToolKey. */
  hostTools: ReadonlyMap<string, TaskEventHostTool>
}

/** The key one host tool has in the stream store. NUL cannot occur in either name. */
export function hostToolKey(host: string, tool: string): string {
  return `${host}\0${tool}`
}

export type TaskEventApplyResult =
  /** frame is null for a frame of a kind this build does not know, skipped in place. */
  | { ok: true; store: TaskEventStore; frame: TaskEventFrame | null }
  | { ok: false; reason: string }

const KNOWN_FRAME_TYPES: ReadonlySet<string> = new Set(['snapshot', 'task', 'host', 'availability', 'host_tool', 'touch'])

// A frame a newer server may send: a type this build does not know, or a
// touch of a topic it does not know. Nothing reads it, so it is skipped.
function isUnknownKind(raw: unknown, type: string): boolean {
  if (!KNOWN_FRAME_TYPES.has(type)) return true
  const topic = (raw as { topic?: unknown }).topic
  return type === 'touch' && typeof topic === 'string' && !EventTopicSchema.safeParse(topic).success
}

/**
 * Applies one frame, as received, to what the tab holds (null before the
 * connection's snapshot). Anything that is not the next frame of the same
 * stream — a gap or a step back in seq, another epoch, a frame of a known
 * kind failing its schema — is refused: the caller discards what it holds and
 * reconnects, since recovery is always a fresh snapshot. A frame of a kind
 * this build does not know takes its place in seq and changes nothing else.
 */
export function applyTaskEventFrame(store: TaskEventStore | null, raw: unknown): TaskEventApplyResult {
  const parsed = TaskEventFrameSchema.safeParse(raw)
  if (!parsed.success) {
    const position = TaskEventPositionSchema.safeParse(raw)
    if (!position.success || !isUnknownKind(raw, position.data.type)) return { ok: false, reason: 'frame failed validation' }
    const refused = outOfPlace(store, position.data)
    if (refused || !store) return { ok: false, reason: refused ?? 'change before a snapshot' }
    return { ok: true, store: { ...store, seq: position.data.seq }, frame: null }
  }
  const frame = parsed.data

  if (frame.type === 'snapshot') {
    return {
      ok: true,
      frame,
      store: {
        epoch: frame.epoch,
        seq: frame.seq,
        tasks: new Map(frame.tasks.map((task) => [task.id, task])),
        hosts: new Map(frame.hosts.map((host) => [host.name, host])),
        availability: new Map(frame.availability.map((entry) => [entry.host, entry.availability])),
        hostTools: new Map(frame.host_tools.map((entry) => [hostToolKey(entry.host, entry.tool), entry])),
      },
    }
  }
  const refused = outOfPlace(store, frame)
  if (refused || !store) return { ok: false, reason: refused ?? 'change before a snapshot' }

  const next: TaskEventStore = { ...store, seq: frame.seq }
  if (frame.type === 'touch') return { ok: true, store: next, frame }
  if (frame.type === 'task') {
    const tasks = new Map(store.tasks)
    if (frame.op === 'removed') tasks.delete(frame.task.id)
    else tasks.set(frame.task.id, frame.task)
    next.tasks = tasks
  } else if (frame.type === 'host') {
    const hosts = new Map(store.hosts)
    if (frame.op === 'removed') {
      hosts.delete(frame.host.name)
      const availability = new Map(store.availability)
      availability.delete(frame.host.name)
      next.availability = availability
      const hostTools = new Map(store.hostTools)
      for (const [key, tool] of hostTools) {
        if (tool.host === frame.host.name) hostTools.delete(key)
      }
      next.hostTools = hostTools
    } else hosts.set(frame.host.name, frame.host)
    next.hosts = hosts
  } else if (frame.type === 'availability') {
    const availability = new Map(store.availability)
    availability.set(frame.host, frame.availability)
    next.availability = availability
  } else if (frame.type === 'host_tool') {
    const hostTools = new Map(store.hostTools)
    hostTools.set(hostToolKey(frame.host, frame.tool), {
      host: frame.host, tool: frame.tool, revision: frame.revision, state: frame.state,
    })
    next.hostTools = hostTools
  }
  return { ok: true, store: next, frame }
}

// Why a frame after the snapshot is not the next one of the stream, if not.
function outOfPlace(store: TaskEventStore | null, frame: { epoch: string; seq: number }): string | null {
  if (!store) return 'change before a snapshot'
  if (frame.epoch !== store.epoch) return 'epoch changed'
  if (frame.seq !== store.seq + 1) return `expected seq ${store.seq + 1}, got ${frame.seq}`
  return null
}

// A host the stream does not list is taken as answered.
function isHostOk(store: TaskEventStore, name: string): boolean {
  return (store.hosts.get(name)?.status ?? 'ok') === 'ok'
}

/**
 * The waits a frame starts: every waiting task of a snapshot, a task added
 * already waiting, a task changed into wait, and a waiting task given a new
 * wait_id — each only while its host is ok in `after`. A host that is not ok
 * keeps its tasks as last observed, so a wait there may have ended already;
 * it is not judged again when the host answers. `before` is what the tab
 * held before the frame.
 */
export function taskWaitStarts(before: TaskEventStore | null, frame: TaskEventFrame, after: TaskEventStore): TaskEventTask[] {
  return frameWaitStarts(before, frame).filter((task) => isHostOk(after, task.host))
}

function frameWaitStarts(before: TaskEventStore | null, frame: TaskEventFrame): TaskEventTask[] {
  if (frame.type === 'snapshot') return frame.tasks.filter((task) => task.state === 'wait')
  if (frame.type !== 'task' || frame.task.state !== 'wait') return []
  if (frame.op === 'added') return [frame.task]
  if (frame.op !== 'changed') return []
  const previous = before?.tasks.get(frame.task.id)
  if (frame.prev_state !== 'wait' || previous?.wait_id !== frame.task.wait_id) return [frame.task]
  return []
}

/**
 * The tasks whose wait gives their pane attention, by task id: every task the
 * store has in wait on a host that is ok, unless this tab cleared that
 * wait_id. It is read from the store as it is, not kept from frame to frame,
 * so a wait shows while it is known to be current and goes when it ends,
 * when its host stops answering, or when it reads unknown — and shows again
 * when it is seen again.
 */
export function attentionFromStore(store: TaskEventStore, cleared: Pick<ReadonlySet<string>, 'has'>): ReadonlyMap<string, TaskEventTask> {
  const flags = new Map<string, TaskEventTask>()
  for (const task of store.tasks.values()) {
    if (task.state !== 'wait' || !isHostOk(store, task.host)) continue
    if (task.wait_id && cleared.has(task.wait_id)) continue
    flags.set(task.id, task)
  }
  return flags
}

/**
 * The tasks waiting on a codex permission request (issue #404) on a host that
 * is ok, which a pane running one offers Input given for, unless this tab
 * marked that wait given already. Unlike the attention, clearing it by hand
 * keeps them: only Input given or the end of the wait takes one away.
 */
export function permissionWaitsFromStore(store: TaskEventStore, given: Pick<ReadonlySet<string>, 'has'>): TaskEventTask[] {
  return [...store.tasks.values()].filter((task) =>
    isHostOk(store, task.host) &&
    // A wait panemux only observed (e1-…) has no signature to mark given.
    isPermissionWait({ ...task, wait_signature: task.wait_id?.startsWith('w1-') ? task.wait_id : undefined }) &&
    !given.has(task.wait_id ?? ''),
  )
}

/** At most this many wait IDs are remembered per record. */
export const WAIT_ID_RECORD_LIMIT = 500

export interface WaitIdRecord {
  has: (waitId: string) => boolean
  add: (waitId: string) => void
  /** Drops every ID not in `waitIds`: called with a snapshot's waits. */
  retainOnly: (waitIds: ReadonlySet<string>) => void
}

/**
 * A list of wait IDs kept in this tab's session storage under `key`, which a
 * reload of the tab keeps and other tabs do not see. Without session storage
 * the list lives in the page's memory.
 */
export function createWaitIdRecord(key: string, storage: () => Storage = () => window.sessionStorage): WaitIdRecord {
  let ids = load()

  function load(): string[] {
    try {
      const value: unknown = JSON.parse(storage().getItem(key) ?? '[]')
      return Array.isArray(value) ? value.filter((id): id is string => typeof id === 'string') : []
    } catch {
      return []
    }
  }

  function save() {
    try {
      storage().setItem(key, JSON.stringify(ids))
    } catch {
      // The record stays in memory.
    }
  }

  return {
    has: (waitId) => ids.includes(waitId),
    add(waitId) {
      ids = [...ids.filter((id) => id !== waitId), waitId].slice(-WAIT_ID_RECORD_LIMIT)
      save()
    },
    retainOnly(waitIds) {
      ids = ids.filter((id) => waitIds.has(id))
      save()
    },
  }
}

/**
 * The dashboard's collected tasks with the state, waiting_for, wait and
 * status_since of every task the stream has — an omitted one included — so a
 * change shows as soon as it is published. Everything else stays as collected.
 */
export function overlayTaskEvents(
  tasks: Task[],
  live: ReadonlyMap<string, TaskEventTask>,
  inputGiven: ReadonlySet<string> = new Set(),
): Task[] {
  if (live.size === 0) return tasks
  return tasks.map((task) => {
    const event = live.get(task.id)
    // A wait marked Input given stays as collected until the stream moves on.
    if (!event || (event.wait_id !== undefined && inputGiven.has(event.wait_id))) return task
    return {
      ...task,
      state: event.state,
      waiting_for: event.waiting_for,
      // A wait panemux only observed (e1-…) has no signature.
      wait_signature: event.wait_id?.startsWith('w1-') ? event.wait_id : undefined,
      // An omitted status_since is the stream's own: the time is not known.
      status_since: event.status_since,
    }
  })
}

/** The collected hosts with the newest availability answers the stream has. */
export function overlayHostAvailability(
  hosts: TaskHost[],
  availability: ReadonlyMap<string, AgentAvailability[]>,
): TaskHost[] {
  if (availability.size === 0) return hosts
  return hosts.map((host) => {
    const probe = availability.get(host.name)
    return probe ? { ...host, availability: probe } : host
  })
}

/**
 * The collected tasks with probe-derived resume actions brought to the
 * stream's newest answers. A missing session file can still forbid the
 * resume, so those answers are kept as collected; the stream's answer is
 * only the probe's.
 */
export function overlayAvailabilityActions(
  tasks: Task[],
  availability: ReadonlyMap<string, AgentAvailability[]>,
): Task[] {
  if (availability.size === 0) return tasks
  return tasks.map((task) => {
    const action = task.actions?.resume
    if (!action || action.reason === 'session_info_missing') return task
    const probe = availability.get(task.host)?.find((item) => item.agent === task.agent && item.capability === 'resume')
    if (!probe) return task
    if (action.status === probe.status && action.reason === probe.reason && action.detail === probe.detail) return task
    return {
      ...task,
      actions: {
        ...task.actions,
        resume: { status: probe.status, reason: probe.reason, detail: probe.detail },
      },
    }
  })
}

/** What a tab shows at the moment a wait starts. */
export interface WaitScreen {
  /** The page is visible and has focus. */
  browserActive: boolean
  layer: 'tasks' | 'workspaces'
  activeWorkspaceId: string | null
  maximizedPaneId: string | null
  /** The tasks the dashboard shows right now: its board after the filters, and its Attention queue. */
  dashboardTaskIds: ReadonlySet<string>
}

/**
 * Whether the person can see a wait now, in which case it is not notified:
 * the browser is active and either one of the panes showing the task
 * (findTaskPanes) is on screen, or the task dashboard is on screen and lists
 * the task. A task no pane shows is visible only on the dashboard.
 */
export function isWaitVisible(taskId: string, panes: readonly TaskPaneRef[], screen: WaitScreen): boolean {
  if (!screen.browserActive) return false
  if (screen.layer === 'tasks') return screen.dashboardTaskIds.has(taskId)
  return panes.some((pane) => pane.workspaceId === screen.activeWorkspaceId &&
    (!screen.maximizedPaneId || screen.maximizedPaneId === pane.paneId))
}

/**
 * A wait's notification: the agent, the host and the task's directory name.
 * Never what the task waits for, conversation text or a prompt.
 */
export function taskWaitNotification(task: TaskEventTask): { title: string; body: string } {
  const directory = task.cwd?.split('/').filter(Boolean).pop()
  const where = `${task.agent} on ${hostLabel(task.host)}`
  return { title: 'Agent waiting', body: directory ? `${where}: ${directory}` : where }
}
