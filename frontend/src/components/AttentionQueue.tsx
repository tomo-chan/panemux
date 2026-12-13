import React, { useEffect, useState } from 'react'
import type { Task, TaskHost } from '../schemas'
import { agentStateText } from '../utils/agentState'
import {
  formatElapsed,
  hostLabel,
  isPermissionWait,
  taskOpenAction,
  taskTitle,
  type TaskPaneRef,
} from '../utils/taskBoard'

export interface AttentionQueueProps {
  /** attentionQueue(tasks, hosts): the waits to show, in order. */
  queue: Task[]
  hosts: TaskHost[]
  /** False until the first list has arrived: nothing is known yet. */
  loaded: boolean
  /** True when the first list could not be read: it is not still coming. */
  failed?: boolean
  /**
   * True when the list shown is the last one read: a read failed since and
   * the event stream is not live, so the waits may have changed.
   */
  stale?: boolean
  /** The panes showing each task, by task ID (findTaskPanes). */
  panes: ReadonlyMap<string, readonly TaskPaneRef[]>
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
  queue, hosts, loaded, failed = false, stale = false, panes, nowMs, onOpen, typeInButton, onInputGiven,
}) => {
  const [errors, setErrors] = useState<ReadonlyMap<string, string>>(new Map())
  const [giving, setGiving] = useState<ReadonlySet<string>>(new Set())
  // A host still connecting has not answered yet; one in error does not.
  // The waits of both are left out alike, since they may be over.
  const connecting = hosts.filter((h) => h.status === 'connecting').length
  const silent = hosts.filter((h) => h.status === 'error').length

  // An error belongs to its wait: once the wait is over it is dropped.
  const waitKeys = queue.map(waitKey).join('\u0001')
  useEffect(() => {
    const live = new Set(waitKeys.split('\u0001'))
    setErrors((current) => ([...current.keys()].every((key) => live.has(key))
      ? current
      : new Map([...current].filter(([key]) => live.has(key)))))
  }, [waitKeys])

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

  const hostsNote = (count: number, what: string) => (count > 0 ? ` · ${count} host${count === 1 ? '' : 's'} ${what}` : '')
  const status = !loaded
    ? (failed ? 'unknown: tasks could not be read' : 'loading…')
    : `${queue.length === 0 ? 'nothing waiting' : `${queue.length} waiting`}${stale ? ' (as of last read)' : ''}${
      hostsNote(silent, 'not answering')}${hostsNote(connecting, 'connecting')}`

  return (
    <section className="td-attention" aria-labelledby="td-attention-title" data-empty={queue.length === 0}>
      <h2 className="td-attention-title">
        <span id="td-attention-title">Attention</span>{' '}
        <span className="td-attention-count" aria-live="polite">{status}</span>
      </h2>
      {queue.length > 0 && (
        <ol className="td-attention-list" onKeyDown={onKeyDown}>
          {queue.map((task) => {
            const open = taskOpenAction(task, panes.get(task.id) ?? [])
            const key = waitKey(task)
            const error = errors.get(key)
            const title = taskTitle(task)
            const blocked = open.kind === 'unavailable'
            const elapsed = task.status_since ? formatElapsed(task.status_since, nowMs) : ''
            // Keyed by task, not by wait, so a wait replaced by the next one
            // keeps the row, and the focus in it.
            return (
              <li key={task.id} className="td-attention-row">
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
                    {elapsed && ` · ${elapsed}`}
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
