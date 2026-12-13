import { agentStateText } from '../utils/agentState'
import React, { useRef } from 'react'
import type { Task } from '../schemas'
import {
  hostLabel,
  isPermissionWait,
  taskOpenAction,
  taskTitle,
} from '../utils/taskBoard'
import type { TaskPaneRef } from '../utils/taskBoard'
import { TaskTerminal } from './TaskTerminal'
import { useTerminalPopupKeyboard } from '../hooks/useTerminalPopupKeyboard'
import { usePreview } from '../hooks/usePreview'
import { usePaneUrlOpen } from '../hooks/usePaneUrlOpen'
import { taskSplitKey } from '../utils/preview'
import { PaneApprovalNotice } from './PaneApprovalNotice'
import { PaneUrlOpenNotice } from './PaneUrlOpenNotice'
import { PreviewSplit } from './PreviewSplit'
import type { TaskTerminalStatus } from './TaskTerminal'

// The task dashboard's Type in pane popup (issue #284): a real terminal on a
// task's tmux session over the board's temporary attach (issue #283), so a
// waiting task can be answered and an idle one given its next instruction
// without leaving the board. TaskDashboard owns the attach's lifecycle; this
// draws it and owns the popup's keyboard rules.

/** Where the board's attach request stands. */
export type TaskAttachPhase =
  | { phase: 'connecting' }
  | { phase: 'ready'; sessionId: string; tmuxSession: string }
  | { phase: 'failed'; error: string }

export type TaskInputChip = 'connecting' | 'connected' | 'disconnected' | 'failed'

export const TASK_INPUT_CHIP_LABELS: Record<TaskInputChip, string> = {
  connecting: 'Connecting',
  connected: 'Connected',
  disconnected: 'Disconnected',
  failed: 'Failed',
}

/** The connection state the header shows, from the attach request and then its terminal. */
export function taskInputChip(attach: TaskAttachPhase, terminal: TaskTerminalStatus): TaskInputChip {
  if (attach.phase === 'connecting') return 'connecting'
  if (attach.phase === 'failed') return 'failed'
  switch (terminal) {
    case 'connected':
      return 'connected'
    case 'failed':
      return 'failed'
    case 'disconnected':
    case 'ended':
      return 'disconnected'
    default:
      return 'connecting'
  }
}

export interface TaskInputPopupProps {
  /** The task as last listed, or as it was when the popup opened if it is listed no more. */
  task: Task
  listed: boolean
  /** The column the task has moved to since the popup opened, by title, or null. */
  movedTo: string | null
  /** The workspace panes already showing the task (findTaskPanes). */
  panes: readonly TaskPaneRef[]
  attach: TaskAttachPhase
  /** Bumped by each retry, so a reconnect to the same attach opens a new WebSocket. */
  attempt: number
  terminal: TaskTerminalStatus
  onTerminalStatus: (status: TaskTerminalStatus) => void
  maximized: boolean
  /** A narrow screen: the popup is a full sheet from the start and has no maximize. */
  sheet: boolean
  /** Distance from the dashboard's top to the bottom of its top bar, which a maximized popup leaves visible. */
  topOffset: number
  onToggleMaximize: () => void
  onClose: () => void
  onRetry: () => void
  onOpenTask: (task: Task) => void
  /** Marks the codex permission request the task waits on answered (issue #404), answering why it failed or null. */
  onInputGiven: (task: Task) => Promise<string | null>
  /** The state pill's colors, as the dashboard's cards use them. */
  stateStyle: React.CSSProperties
}

export const TaskInputPopup: React.FC<TaskInputPopupProps> = ({
  task,
  listed,
  movedTo,
  panes,
  attach,
  attempt,
  terminal,
  onTerminalStatus,
  maximized,
  sheet,
  topOffset,
  onToggleMaximize,
  onClose,
  onRetry,
  onOpenTask,
  onInputGiven,
  stateStyle,
}) => {
  const dialogRef = useRef<HTMLDivElement>(null)
  const bodyRef = useRef<HTMLDivElement>(null)
  const chip = taskInputChip(attach, terminal)
  const title = taskTitle(task)
  const tmuxSession = attach.phase === 'ready' ? attach.tmuxSession : task.location.tmux_session ?? ''
  const openAction = taskOpenAction(task, panes)
  const isMaximized = maximized && !sheet
  // Paths open beside the terminal (issue #385), read from the task's host
  // when it is an SSH host, and a localhost URL of a task on an SSH host
  // opens there through its relay (issue #387); the preview is hidden
  // whenever the terminal is not connected.
  const preview = usePreview(attach.phase === 'ready' ? attach.sessionId : '', chip === 'connected', task.host !== '')
  // URLs open as in a pane (issue #386): a localhost URL beside the
  // terminal — on an SSH host, through its relay (issue #387). The attach is not a pane, so no
  // forward is asked for it, and the opener is keyed by the terminal itself
  // — each Retry or Reconnect is a new one, even on the same attach — so a
  // request raised by the terminal that was replaced is dropped with it.
  const terminalKey = attach.phase === 'ready' ? `${attach.sessionId}:${attempt}` : ''
  const urlOpen = usePaneUrlOpen(terminalKey, {
    forward: false,
    // Offered only while the preview can open.
    previewUrl: chip === 'connected' ? preview.openUrl : undefined,
  })

  useTerminalPopupKeyboard({
    dialogRef,
    bodyRef,
    headSelector: '.td-input-head',
    connected: chip === 'connected',
    sheet,
    onClose,
    onToggleMaximize,
  })

  const notSent = (() => {
    if (attach.phase === 'failed') {
      return { text: `Could not connect: ${attach.error.replace(/\.$/, '')}.`, action: 'Retry' }
    }
    if (attach.phase !== 'ready') return null
    switch (terminal) {
      case 'failed':
        return { text: 'Could not connect to the terminal.', action: 'Retry' }
      case 'disconnected':
        return { text: 'Disconnected.', action: 'Reconnect' }
      case 'ended':
        return { text: 'The tmux client ended.', action: 'Reconnect' }
      default:
        return null
    }
  })()

  const notice = !listed
    ? `The board no longer lists this task. This terminal stays on ${title}.`
    : movedTo
      ? `Moved to ${movedTo} on the board. This terminal stays on ${title}.`
      : null

  // The terminal's area: the popup's keyboard rules treat every key typed in
  // it as the terminal's own, so the preview sits beside it, not inside.
  const terminalBody = (
    <div ref={bodyRef} className="td-input-body" data-input={chip === 'connected' ? 'on' : 'off'}>
      {attach.phase === 'ready' ? (
        <TaskTerminal
          key={terminalKey}
          sessionId={attach.sessionId}
          onStatus={onTerminalStatus}
          onPreviewPath={preview.open}
          onLinkActivate={urlOpen.openUrl}
          onBrowserOpenRequest={urlOpen.requestOpen}
        />
      ) : (
        <div className="td-input-blank">
          {attach.phase === 'connecting' ? (
            <>
              <strong>Connecting to tmux {tmuxSession}…</strong>
              <span>Keys are not sent until it connects.</span>
            </>
          ) : (
            <strong>Not connected.</strong>
          )}
        </div>
      )}
    </div>
  )

  return (
    <div className="td-input-layer" data-maximized={isMaximized} data-sheet={sheet}>
      <div className="td-input-backdrop" aria-hidden="true" />
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-label={`Type in pane: ${title}`}
        tabIndex={-1}
        className="td-input"
        data-maximized={isMaximized}
        data-sheet={sheet}
        style={{ '--td-input-top': `${topOffset}px` } as React.CSSProperties}
      >
        <header
          className="td-input-head"
          data-testid="task-input-header"
          onDoubleClick={(event) => {
            if (sheet || (event.target as HTMLElement).closest('button, a')) return
            onToggleMaximize()
          }}
        >
          <div className="td-input-titlebar">
            <span className="td-pill" style={stateStyle}>
              {agentStateText(task.state)}
            </span>
            <h2 className="td-input-title">{title}</h2>
            <span className="td-input-chip" data-status={chip} data-testid="task-input-status" aria-live="polite">
              <span className="td-input-chip-dot" aria-hidden="true" />
              {TASK_INPUT_CHIP_LABELS[chip]}
            </span>
            <span className="td-spacer" />
            {openAction.kind !== 'unavailable' && (
              <button
                type="button"
                className="td-btn td-btn-sm"
                aria-label={`${openAction.kind === 'goto' ? 'Go to pane' : 'Open'}: ${title}`}
                onClick={() => onOpenTask(task)}
              >
                {openAction.kind === 'goto' ? 'Go to pane' : 'Open'}
              </button>
            )}
            {!sheet && (
              <button
                type="button"
                className="td-btn td-btn-sm td-input-max"
                aria-pressed={isMaximized}
                aria-label={isMaximized ? 'Restore size' : 'Maximize'}
                aria-keyshortcuts="Meta+Shift+Enter Control+Shift+Enter"
                title={isMaximized ? 'Restore size (Cmd/Ctrl+Shift+Enter)' : 'Maximize (Cmd/Ctrl+Shift+Enter)'}
                onClick={onToggleMaximize}
              >
                <span aria-hidden="true">{isMaximized ? '⤡' : '⤢'}</span>
              </button>
            )}
            <button
              type="button"
              className="td-btn td-btn-sm"
              aria-keyshortcuts="Meta+Shift+Escape Control+Shift+Escape"
              onClick={onClose}
            >
              Close
            </button>
          </div>
          <div className="td-input-meta td-mono">
            {hostLabel(task.host)} · {task.agent} · tmux: {tmuxSession}
          </div>
        </header>

        {isPermissionWait(task) && (
          <PaneApprovalNotice
            key={task.wait_signature}
            waits={1}
            onInputGiven={async () => {
              const failure = await onInputGiven(task)
              // The strip goes, and its button with the focus: the terminal takes the keys again.
              if (!failure) bodyRef.current?.querySelector<HTMLElement>('.xterm-helper-textarea')?.focus()
              return failure
            }}
          />
        )}
        {notice && (
          <div role="status" className="td-input-note">
            {notice}
          </div>
        )}
        {panes.length > 0 && (
          <p className="td-input-note">
            {panes.length === 1
              ? `Pane ${panes[0].paneTitle} shows this tmux session too. Input from either reaches the same session, and`
              : `Panes ${panes.map((p) => p.paneTitle).join(', ')} show this tmux session too. Input from any of them reaches the same session, and`}
            {' '}the window takes the size of the client that was used last.
          </p>
        )}
        {openAction.kind === 'unavailable' && (
          <p className="td-input-note">Cannot open in a pane: {openAction.reason}.</p>
        )}
        {notSent && (
          <div role="alert" className="td-input-note" data-tone="error">
            {notSent.text} Input is not being sent.
            <button type="button" className="td-btn td-btn-sm" onClick={onRetry}>
              {notSent.action}
            </button>
          </div>
        )}

        <div className="td-input-split">
          <PreviewSplit
            splitKey={taskSplitKey(task.id)}
            view={preview.view}
            terminal={
              <>
                {terminalBody}
                {/* Over the terminal only, so an open preview's header stays in view. */}
                <PaneUrlOpenNotice
                  pendingUrl={urlOpen.pendingUrl}
                  source={urlOpen.pendingSource}
                  canPreview={urlOpen.canPreview}
                  error={urlOpen.error}
                  onPreview={urlOpen.previewPendingOpen}
                  onConfirm={urlOpen.confirmPendingOpen}
                  onDismiss={urlOpen.dismissPendingOpen}
                  onDismissError={urlOpen.dismissError}
                />
              </>
            }
            onChoose={preview.open}
            onReload={preview.reload}
            onClose={preview.close}
          />
        </div>

        <footer className="td-input-foot">
          Esc goes to the terminal · Cmd/Ctrl+Shift+Esc closes
          {!sheet && ' · Cmd/Ctrl+Shift+Enter maximizes'} · Closing leaves the agent and its tmux session running
        </footer>
      </div>
    </div>
  )
}
