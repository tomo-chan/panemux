import type { EventTopic, TaskEventFrame } from '../schemas'

// The event stream says what changed; each screen reads its own data again
// when its topic is touched, instead of polling on a timer. A reconnect's
// snapshot touches everything, since anything may have changed while the
// tab was not listening. See docs/backend/tasks/events.md.
const listeners = new Map<EventTopic, Set<() => void>>()

export function onTopic(topic: EventTopic, listener: () => void): () => void {
  const set = listeners.get(topic) ?? new Set()
  listeners.set(topic, set)
  set.add(listener)
  return () => set.delete(listener)
}

function touch(topic: EventTopic) {
  for (const listener of [...(listeners.get(topic) ?? [])]) listener()
}

export const STREAM_DOWN_READ_MS = 30_000
let streamDownTimer: ReturnType<typeof setInterval> | undefined
let streamLive = false

// While the stream is not live no touch arrives, so every topic is touched
// on a slow timer until it is; its snapshot then touches them all once more.
export function setStreamLive(live: boolean) {
  streamLive = live
  if (live) {
    clearInterval(streamDownTimer)
    streamDownTimer = undefined
  } else if (streamDownTimer === undefined) {
    streamDownTimer = setInterval(() => (['tasks', 'sessions'] as const).forEach(touch), STREAM_DOWN_READ_MS)
  }
}

/** Ends the stream-down reads when the stream's owner goes away. */
export function endStream() {
  setStreamLive(true)
  streamLive = false
}

/** Whether a change the server announces will reach this tab as a touch. */
export function isStreamLive(): boolean {
  return streamLive
}

// A task frame may follow a branch switch in a pane. A task arriving, leaving or changing state also
// changes the task list beyond what the stream overlays on it: the list read
// is what starts summaries and answers which actions the new state allows.
// A change within one state (its wait reason, its directory) is overlaid, so
// it skips the list read and the per-task Git lookups and summary joins that
// read costs.
export function touchTopicsFor(frame: TaskEventFrame) {
  if (frame.type === 'touch') touch(frame.topic)
  else if (frame.type === 'availability' || frame.type === 'host_tool') return
  else if (frame.type === 'host') touch('tasks')
  else if (frame.type === 'task' && frame.op === 'changed' && frame.prev_state === frame.task.state) {
    touch('sessions')
  } else (['tasks', 'sessions'] as const).forEach(touch)
}
