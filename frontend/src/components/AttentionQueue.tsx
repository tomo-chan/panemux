import React, { useState } from 'react'
import type { Task, TaskHost } from '../schemas'
import { agentStateText } from '../utils/agentState'
import {
  attentionQueue,
  formatElapsed,
  hostLabel,
  isPermissionWait,
  taskOpenAction,
  taskTitle,
  type TaskPaneRef,
} from '../utils/taskBoard'

export interface AttentionQueueProps {
  tasks: Task[]
  hosts: TaskHost[]
  /** False until the first list has arrived: nothing is known yet. */
  loaded: boolean
  /** True when the first list could not be read: it is not still coming. */
  failed?: boolean
  panes: ReadonlyMap<string, TaskPaneRef | null>
  nowMs: number
  onOpen: (task: Task) => void
  /** The board's own Type in pane button for a task, or nothing. */
  typeInButton: (task: Task) => React.ReactNode
  /** Answers why marking the wait answered failed, or null. */
  onInputGiven: (task: Task) => Promise<string | null>
}

// A wait's identity: the same task waiting again is a new wait.
const waitKey = (task: Task) => `${task.id}\u0000${task.wait_signature ?? ''}`

/**
 * The first thing on the board: what is waiting for the person, the longest
 * wait first, whatever the filters below show. Answering happens in the
 * agent's terminal; this only takes the person there. A Codex wait raised by
 * its permission hook can also be marked answered (Input given). See
 * docs/ui/tasks.md#attention-queue.
 */
export const AttentionQueue: React.FC<AttentionQueueProps> = ({
  tasks, hosts, loaded, failed = false, panes, nowMs, onOpen, typeInButton, onInputGiven,
}) => {
  const queue = attentionQueue(tasks, hosts)
  const [errors, setErrors] = useState<ReadonlyMap<string, string>>(new Map())
  const [giving, setGiving] = useState<ReadonlySet<string>>(new Set())
  const silent = hosts.filter((h) => h.status !== 'ok').length

  const giveInput = async (task: Task) => {
    const key = waitKey(task)
    setGiving((current) => new Set(current).add(key))
    const failure = await onInputGiven(task)
    setGiving((current) => {
      const next = new Set(current)
      next.delete(key)
      return next
    })
    setErrors((current) => {
      const next = new Map(current)
      if (failure === null) next.delete(key)
      else next.set(key, failure)
      return next
    })
  }

  // j and k move between rows while the list has focus (WCAG 2.1.4: a
  // single-key shortcut that is active only when its component has focus),
  // from whichever control of a row has focus.
  const onKeyDown = (event: React.KeyboardEvent<HTMLOListElement>) => {
    if (event.key !== 'j' && event.key !== 'k') return
    if (event.metaKey || event.ctrlKey || event.altKey) return
    const rows = [...event.currentTarget.querySelectorAll<HTMLElement>('[data-attention-row]')]
    const current = (document.activeElement as HTMLElement | null)?.closest('li')
    const at = rows.findIndex((row) => row.closest('li') === current)
    const next = rows[Math.min(rows.length - 1, Math.max(0, at + (event.key === 'j' ? 1 : -1)))]
    if (!next) return
    event.preventDefault()
    next.focus()
  }

  const status = !loaded
    ? (failed ? 'unknown: tasks could not be read' : 'loading…')
    : `${queue.length === 0 ? 'nothing waiting' : `${queue.length} waiting`}${
      silent > 0 ? ` · ${silent} host${silent === 1 ? '' : 's'} not answering` : ''}`

  return (
    <section
      className="td-attention"
      aria-labelledby="td-attention-title"
      data-empty={queue.length === 0}
      data-unknown={!loaded || silent > 0}
    >
      <h2 id="td-attention-title" className="td-attention-title">
        Attention <span className="td-attention-count" aria-live="polite">{status}</span>
      </h2>
      {queue.length > 0 && (
        <ol className="td-attention-list" onKeyDown={onKeyDown}>
          {queue.map((task) => {
            const open = taskOpenAction(task, panes.get(task.id) ?? null)
            const key = waitKey(task)
            const error = errors.get(key)
            const title = taskTitle(task)
            const blocked = open.kind === 'unavailable'
            return (
              <li key={key} className="td-attention-row">
                <button
                  type="button"
                  className="td-attention-open"
                  data-attention-row
                  aria-disabled={blocked}
                  onClick={() => { if (!blocked) onOpen(task) }}
                >
                  <span className="td-attention-state">{agentStateText(task.state)}</span>
                  <span className="td-attention-name">{title}</span>
                  <span className="td-attention-meta">
                    {hostLabel(task.host)} · {task.agent}
                    {task.status_since && ` · ${formatElapsed(task.status_since, nowMs)}`}
                  </span>
                  {task.waiting_for && <span className="td-attention-why">{task.waiting_for}</span>}
                  {blocked && <span className="td-attention-why">Cannot open from here: {open.reason}</span>}
                </button>
                {typeInButton(task)}
                {isPermissionWait(task) && (
                  <button
                    type="button"
                    className="td-btn"
                    aria-label={`Input given: ${title}`}
                    disabled={giving.has(key)}
                    onClick={() => void giveInput(task)}
                  >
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
