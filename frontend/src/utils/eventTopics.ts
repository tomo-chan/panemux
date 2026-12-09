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

// A task's change also moves the Agent Board's observed identities and may
// change a pane's branch, so it touches those topics too.
export function touchTopicsFor(frame: TaskEventFrame) {
  if (frame.type === 'touch') touch(frame.topic)
  else if (frame.type === 'host') touch('tasks')
  else (['tasks', 'board', 'sessions'] as const).forEach(touch)
}
