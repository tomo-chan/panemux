import React, { useState } from 'react'
import type { Task, TaskHost } from '../schemas'
import { agentStateText } from '../utils/agentState'
import {
  attentionQueue,
  formatElapsed,
  hostLabel,
  isPermissionWait,
  taskInputAction,
  taskOpenAction,
  taskTitle,
  type TaskPaneRef,
} from '../utils/taskBoard'

export interface AttentionQueueProps {
  tasks: Task[]
  hosts: TaskHost[]
  panes: ReadonlyMap<string, TaskPaneRef | null>
  nowMs: number
  onOpen: (task: Task) => void
  onTypeIn: (task: Task, element: HTMLElement) => void
  /** Answers why marking the wait answered failed, or null. */
  onInputGiven: (task: Task) => Promise<string | null>
}

/**
 * The first thing on the board: what is waiting for the person, the longest
 * wait first, whatever the filters below show. Answering happens in the
 * agent's terminal; this only takes the person there. A Codex wait raised by
 * its permission hook can also be marked answered (Input given). See
 * docs/ui/tasks.md#attention-queue.
 */
export const AttentionQueue: React.FC<AttentionQueueProps> = ({ tasks, hosts, panes, nowMs, onOpen, onTypeIn, onInputGiven }) => {
  const queue = attentionQueue(tasks, hosts)
  const [errors, setErrors] = useState<ReadonlyMap<string, string>>(new Map())

  const giveInput = async (task: Task) => {
    const failure = await onInputGiven(task)
    setErrors((current) => {
      const next = new Map(current)
      if (failure === null) next.delete(task.id)
      else next.set(task.id, failure)
      return next
    })
  }

  // j and k move between rows while the list has focus (WCAG 2.1.4: a
  // single-key shortcut that is active only when its component has focus).
  const onKeyDown = (event: React.KeyboardEvent<HTMLOListElement>) => {
    if (event.key !== 'j' && event.key !== 'k') return
    if (event.metaKey || event.ctrlKey || event.altKey) return
    const rows = [...event.currentTarget.querySelectorAll<HTMLElement>('[data-attention-row]')]
    const at = rows.findIndex((row) => row.contains(document.activeElement))
    const next = rows[Math.min(rows.length - 1, Math.max(0, at + (event.key === 'j' ? 1 : -1)))]
    if (!next) return
    event.preventDefault()
    next.focus()
  }

  return (
    <section className="td-attention" aria-labelledby="td-attention-title" data-empty={queue.length === 0}>
      <h2 id="td-attention-title" className="td-attention-title">
        Attention <span className="td-attention-count" aria-live="polite">{queue.length === 0 ? 'nothing waiting' : `${queue.length} waiting`}</span>
      </h2>
      {queue.length > 0 && (
        <ol className="td-attention-list" onKeyDown={onKeyDown}>
          {queue.map((task) => {
            const pane = panes.get(task.id) ?? null
            const open = taskOpenAction(task, pane)
            const input = taskInputAction(task, pane)
            const error = errors.get(task.id)
            return (
              <li key={task.id} className="td-attention-row">
                <button
                  type="button"
                  className="td-attention-open"
                  data-attention-row
                  disabled={open.kind === 'unavailable'}
                  title={open.kind === 'unavailable' ? open.reason : undefined}
                  onClick={() => onOpen(task)}
                >
                  <span className="td-attention-state">{agentStateText(task.state)}</span>
                  <span className="td-attention-name">{taskTitle(task)}</span>
                  <span className="td-attention-meta">
                    {hostLabel(task.host)} · {task.agent}
                    {task.status_since && ` · ${formatElapsed(task.status_since, nowMs)}`}
                  </span>
                  {task.waiting_for && <span className="td-attention-why">{task.waiting_for}</span>}
                  {open.kind === 'unavailable' && <span className="td-attention-why">Cannot open from here: {open.reason}</span>}
                </button>
                {input?.kind === 'available' && (
                  <button type="button" className="td-btn" onClick={(event) => onTypeIn(task, event.currentTarget)}>
                    Type in pane
                  </button>
                )}
                {isPermissionWait(task) && (
                  <button type="button" className="td-btn" onClick={() => void giveInput(task)}>
                    Input given
                  </button>
                )}
                {error && <span role="alert" className="td-attention-error">{error}</span>}
              </li>
            )
          })}
        </ol>
      )}
    </section>
  )
}
