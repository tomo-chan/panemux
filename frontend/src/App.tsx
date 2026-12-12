import React, { useState, useCallback, useEffect, useMemo, useRef } from 'react'
import { AGENT_STATE } from './utils/agentState'
import { SplitContainer, LayoutActionsContext } from './components/SplitContainer'
import { PaneSettingsDialog } from './components/PaneSettingsDialog'
import { AddSSHHostDialog } from './components/AddSSHHostDialog'
import { WorkspacePickerDialog, type WorkspaceDestination } from './components/WorkspacePickerDialog'
import { ConfirmDialog } from './components/ConfirmDialog'
import { WorkspaceTabs } from './components/WorkspaceTabs'
import { CommandPalette } from './components/CommandPalette'
import { CommandHistoryPanel } from './components/CommandHistoryPanel'
import { BoardDashboardPanel } from './components/BoardDashboardPanel'
import { TaskDashboard, INITIAL_TASK_DASHBOARD_VIEW_STATE, type TaskDashboardViewState } from './components/TaskDashboard'
import { loadTaskDashboardPrefs, saveTaskDashboardPrefs } from './utils/taskDashboardPrefs'
import type { BoardPaneRef } from './components/BoardDashboardPanel'
import { useLayout } from './hooks/useLayout'
import { usePaneSettings } from './hooks/usePaneSettings'
import { useTaskEvents, type TaskEventChange } from './hooks/useTaskEvents'
import { useBrowserNotificationPermission } from './hooks/useBrowserNotificationPermission'
import { useSessionsOverview } from './hooks/useSessionsOverview'
import { useGitInfoSnapshotMap } from './hooks/useGitInfo'
import { useBoardSessionToken } from './hooks/useBoardSessionToken'
import { useTasks, type HostTerminalType } from './hooks/useTasks'
import { DisplayConfig } from './types'
import { TERMINAL_FONT_FAMILY } from './utils/fonts'
import { collectLeafPanes, findPaneById, generatePaneId, layoutContainsPane } from './utils/layoutTree'
import type { MovePanePlacement } from './hooks/useLayout'
import type { WorkspacePaneSummary, WorkspaceSummary } from './components/WorkspaceTabs'
import type { Workspace, GitInfo, LayoutChild, LayoutNode, SessionInfo, SSHConfigHost, Task, TaskEventTask } from './schemas'
import {
  attentionFromStore,
  createWaitIdRecord,
  isWaitVisible,
  overlayTaskEvents,
  permissionWaitsFromStore,
  taskWaitNotification,
  taskWaitStarts,
} from './utils/taskEvents'
import { postInputGiven } from './utils/inputGiven'
import {
  DEFAULT_TASK_DASHBOARD_SHORTCUT,
  findTaskPane,
  formatShortcut,
  isShortcut,
  paneConfigForHost,
  paneConfigForTask,
  waitingCount,
} from './utils/taskBoard'
import type { TaskOpenAction } from './utils/taskBoard'

const DEFAULT_DISPLAY: DisplayConfig = { show_header: true, show_status_bar: true }
const NO_APPROVAL_WAITS: TaskEventTask[] = []

// The two layers of issue #252: the task dashboard, and the workspaces with
// their panes. The workspaces stay mounted while the dashboard is shown, so
// every terminal keeps its connection and scrollback.
type Layer = 'tasks' | 'workspaces'

// How long a pane opened from the dashboard stays outlined.
const TASK_PANE_FLASH_MS = 1800

const cornerButtonStyle: React.CSSProperties = {
  padding: '6px 10px',
  backgroundColor: '#252526',
  color: '#888',
  border: '1px solid #444',
  borderRadius: '4px',
  fontFamily: TERMINAL_FONT_FAMILY,
  fontSize: '11px',
  cursor: 'pointer',
}

const tasksButtonStyle: React.CSSProperties = {
  display: 'flex',
  alignItems: 'center',
  gap: 8,
  flexShrink: 0,
  padding: '0 14px',
  minHeight: 34,
  backgroundColor: '#26303c',
  color: '#dbe8f5',
  border: 'none',
  borderRight: '1px solid #333842',
  fontFamily: TERMINAL_FONT_FAMILY,
  fontSize: '12px',
  cursor: 'pointer',
  whiteSpace: 'nowrap',
}

const tasksBadgeStyle: React.CSSProperties = {
  backgroundColor: AGENT_STATE.wait.color,
  color: '#1b1c1f',
  borderRadius: 999,
  padding: '0 6px',
  fontSize: '11px',
  fontWeight: 600,
}

export const App: React.FC = () => {
  const {
    layout,
    workspaces,
    displayConfig,
    error,
    updateSizes,
    splitPane,
    closePane,
    swapPanes,
    createPane,
    createNamedWorkspace,
    movePane,
    setActiveWorkspace,
    addWorkspace,
    deleteWorkspace,
    renameWorkspace,
    setWorkspaceTabPosition,
    setWorkspaceVerticalBarWidth,
  } = useLayout()
  const [taskDashboardPrefs] = useState(loadTaskDashboardPrefs)
  const [taskDashboardViewState, setTaskDashboardViewState] = useState<TaskDashboardViewState>(() => ({
    ...INITIAL_TASK_DASHBOARD_VIEW_STATE, laneMode: taskDashboardPrefs.groupMode,
    viewMode: taskDashboardPrefs.viewMode, sort: taskDashboardPrefs.sort,
  }))
  const savedTaskPrefs = useRef(taskDashboardPrefs)
  useEffect(() => {
    // Loading defaults must not replace a record this build cannot understand.
    const prefs: typeof taskDashboardPrefs = { version: 1, groupMode: taskDashboardViewState.laneMode,
      viewMode: taskDashboardViewState.viewMode, sort: taskDashboardViewState.sort }
    const previous = savedTaskPrefs.current
    if (previous.groupMode === prefs.groupMode && previous.viewMode === prefs.viewMode &&
      previous.sort.key === prefs.sort.key && previous.sort.direction === prefs.sort.direction) return
    saveTaskDashboardPrefs(prefs)
    savedTaskPrefs.current = prefs
  }, [taskDashboardViewState.laneMode, taskDashboardViewState.viewMode, taskDashboardViewState.sort])
  const [maximizedPaneIdsByWorkspace, setMaximizedPaneIdsByWorkspace] = useState<Record<string, string | null>>({})
  const [dragSourcePaneId, setDragSourcePaneId] = useState<string | null>(null)
  const [activePaneId, setActivePaneId] = useState<string | null>(null)
  // The tasks whose wait gives their pane attention (issue #279), by task id.
  // A pane, and the workspace holding it, has attention while one of these
  // tasks matches it.
  const [attentionTasks, setAttentionTasks] = useState<ReadonlyMap<string, TaskEventTask>>(() => new Map())
  const attentionTasksRef = useRef(attentionTasks)
  attentionTasksRef.current = attentionTasks
  // The wait IDs this tab has notified, and those whose attention a person
  // cleared here, kept in session storage so a reload repeats neither.
  const [notifiedWaits] = useState(() => createWaitIdRecord('panemux.taskWaits.notified'))
  const [clearedWaits] = useState(() => createWaitIdRecord('panemux.taskWaits.cleared'))
  const attentionPaneIds = useMemo(() => {
    const paneIds = new Set<string>()
    for (const task of attentionTasks.values()) {
      const pane = findTaskPane(task, workspaces?.items ?? [])
      if (pane) paneIds.add(pane.paneId)
    }
    return paneIds
  }, [attentionTasks, workspaces?.items])
  // The codex permission waits a pane of this tab marked Input given (issue
  // #404); with those the dashboard marked, see answeredWaits.
  const [givenWaits, setGivenWaits] = useState<ReadonlySet<string>>(() => new Set())
  const markInputGiven = useCallback(async (task: TaskEventTask) => {
    const signature = task.wait_id ?? ''
    const failure = await postInputGiven(signature, task.host)
    if (!failure) setGivenWaits((current) => new Set(current).add(signature))
    return failure
  }, [])
  const { isOpen, currentPane, sshConnectionNames, saveError, isSaving, openSettings, closeSettings, saveSettings, addSSHConfigHost, detectShell, browseDirectories } =
    usePaneSettings(layout, updateSizes)

  // The workspace whose deletion is being confirmed. The title is kept
  // alongside the id so the question survives the list changing underneath it.
  const [workspacePendingDelete, setWorkspacePendingDelete] = useState<{ id: string; title: string } | null>(null)
  const [isAddSSHHostOpen, setIsAddSSHHostOpen] = useState(false)
  const [addSSHHostError, setAddSSHHostError] = useState<string | null>(null)
  const [isAddSSHHostSaving, setIsAddSSHHostSaving] = useState(false)
  const [createPaneError, setCreatePaneError] = useState<string | null>(null)
  const [movePaneError, setMovePaneError] = useState<string | null>(null)
  const [pendingFocusedPaneId, setPendingFocusedPaneId] = useState<string | null>(null)
  const sessionsById = useSessionsOverview(Boolean(workspaces))
  const { token: boardToken, commandCenterEnabled, agentBoardEnabled } = useBoardSessionToken()
  const [isCommandPaletteOpen, setIsCommandPaletteOpen] = useState(false)
  const [isCommandHistoryOpen, setIsCommandHistoryOpen] = useState(false)
  const [isBoardDashboardOpen, setIsBoardDashboardOpen] = useState(false)
  const boardDashboardAvailable = agentBoardEnabled && boardToken !== ''
  const [layer, setLayer] = useState<Layer>('workspaces')
  const tasksState = useTasks(layer === 'tasks')
  const [flashPaneId, setFlashPaneId] = useState<string | null>(null)
  // display.task_dashboard_shortcut, which GET /api/display reports already
  // defaulted; the fallback covers only the moment before it arrives.
  const taskShortcutKey = displayConfig?.task_dashboard_shortcut ?? DEFAULT_TASK_DASHBOARD_SHORTCUT
  const taskShortcut = useMemo(() => {
    const isMac = /Mac|iPhone|iPad/.test(navigator.userAgent)
    return {
      label: formatShortcut(taskShortcutKey, isMac),
      aria: `${isMac ? 'Meta' : 'Control'}+Shift+${taskShortcutKey.toUpperCase()}`,
    }
  }, [taskShortcutKey])
  const workspaceLayerRef = React.useRef<HTMLDivElement>(null)

  const paneMetadataByID = useMemo(() => {
    const metadata = new Map<string, { paneTitle: string; workspaceId: string; workspaceTitle: string }>()
    if (!workspaces) return metadata

    for (const workspace of workspaces.items) {
      collectPaneMetadata(workspace.layout, workspace.id, workspace.title, metadata)
    }

    return metadata
  }, [workspaces])
  const overviewPaneIds = useMemo(() => Array.from(paneMetadataByID.keys()), [paneMetadataByID])
  const gitInfoById = useGitInfoSnapshotMap(overviewPaneIds)

  // Configured panes provide titles; the participation API determines visibility.
  const boardPanes = useMemo(() => collectBoardPanes(workspaces?.items ?? []), [workspaces])
  const workspaceSummaries = useMemo(() => {
    const summaries: Record<string, WorkspaceSummary> = {}
    if (!workspaces) return summaries

    for (const workspace of workspaces.items) {
      const panes = collectWorkspacePaneSummaries(
        workspace.layout.children,
        sessionsById,
        gitInfoById,
        attentionPaneIds,
      )

      summaries[workspace.id] = {
        paneCount: panes.length,
        connectedCount: panes.filter((pane) => pane.state === 'connected').length,
        disconnectedCount: panes.filter((pane) => pane.state === 'disconnected').length,
        exitedCount: panes.filter((pane) => pane.state === 'exited').length,
        pendingCount: panes.filter((pane) => pane.state === 'pending').length,
        panes,
      }
    }

    return summaries
  }, [attentionPaneIds, gitInfoById, sessionsById, workspaces])

  const activeWorkspaceId = workspaces?.active ?? null
  // From the last collection: the dashboard collects only while it is shown,
  // so this is how many tasks were waiting when it was last looked at.
  const maximizedPaneId = useMemo(() => {
    if (!activeWorkspaceId || !layout) return null
    const paneId = maximizedPaneIdsByWorkspace[activeWorkspaceId] ?? null
    if (!paneId || !layoutContainsPane(layout, paneId)) return null
    return paneId
  }, [activeWorkspaceId, layout, maximizedPaneIdsByWorkspace])

  useEffect(() => {
    if (!workspaces) return

    const activeWorkspaceIDs = new Set(workspaces.items.map((workspace) => workspace.id))
    setMaximizedPaneIdsByWorkspace((current) => {
      let changed = false
      const next: Record<string, string | null> = {}

      for (const [workspaceID, paneID] of Object.entries(current)) {
        if (!activeWorkspaceIDs.has(workspaceID)) {
          changed = true
          continue
        }
        next[workspaceID] = paneID
      }

      return changed ? next : current
    })
  }, [workspaces])

  const setMaximizedPaneId = useCallback((paneId: string | null) => {
    if (!activeWorkspaceId) return
    setMaximizedPaneIdsByWorkspace((current) => {
      if ((current[activeWorkspaceId] ?? null) === paneId) return current
      return { ...current, [activeWorkspaceId]: paneId }
    })
  }, [activeWorkspaceId])

  const attentionWorkspaceIds = useMemo(() => {
    const workspaceIds = new Set<string>()
    if (!workspaces) return workspaceIds

    for (const paneId of attentionPaneIds) {
      const workspace = workspaces.items.find((item) => layoutContainsPane(item.layout, paneId))
      if (workspace) workspaceIds.add(workspace.id)
    }

    return workspaceIds
  }, [attentionPaneIds, workspaces])

  // Clearing attention by hand — focusing or clicking a pane, selecting a
  // workspace — clears it for the waits that gave it, and records them so a
  // reload's snapshot does not bring it back.
  const clearAttentionWhere = useCallback((matches: (paneId: string, workspaceId: string) => boolean) => {
    const current = attentionTasksRef.current
    let next: Map<string, TaskEventTask> | null = null
    for (const [taskId, task] of current) {
      const pane = findTaskPane(task, workspaces?.items ?? [])
      if (!pane || !matches(pane.paneId, pane.workspaceId)) continue
      next ??= new Map(current)
      next.delete(taskId)
      if (task.wait_id) clearedWaits.add(task.wait_id)
    }
    if (!next) return
    attentionTasksRef.current = next
    setAttentionTasks(next)
  }, [clearedWaits, workspaces?.items])

  const clearWorkspaceAttention = useCallback((workspaceId: string) => {
    clearAttentionWhere((_paneId, paneWorkspaceId) => paneWorkspaceId === workspaceId)
  }, [clearAttentionWhere])

  const clearPaneAttention = useCallback((paneId: string) => {
    if (!attentionPaneIds.has(paneId)) return
    clearAttentionWhere((attentionPaneId) => attentionPaneId === paneId)
  }, [attentionPaneIds, clearAttentionWhere])

  // A notification's click: bring the app forward and show its pane — in its
  // workspace, out from behind another maximized pane — focused and outlined.
  const revealPane = useCallback((workspaceId: string, paneId: string) => {
    window.focus()
    setLayer('workspaces')
    setMaximizedPaneIdsByWorkspace((current) => {
      const maximized = current[workspaceId] ?? null
      return maximized && maximized !== paneId ? { ...current, [workspaceId]: null } : current
    })
    clearPaneAttention(paneId)
    clearWorkspaceAttention(workspaceId)
    setActivePaneId(paneId)
    setFlashPaneId(paneId)
    setPendingFocusedPaneId(paneId)
    setActiveWorkspace(workspaceId).catch(console.error)
  }, [clearPaneAttention, clearWorkspaceAttention, setActiveWorkspace])

  // A notification for a task no pane shows opens the dashboard on it. The
  // sequence outlives a handled (cleared) request, so the dashboard never
  // sees a number it has already handled.
  const [taskFocusRequest, setTaskFocusRequest] = useState<{ taskId: string; seq: number } | null>(null)
  const taskFocusSeq = useRef(0)
  const revealTask = useCallback((taskId: string) => {
    window.focus()
    setLayer('tasks')
    taskFocusSeq.current += 1
    setTaskFocusRequest({ taskId, seq: taskFocusSeq.current })
  }, [])
  const clearTaskFocusRequest = useCallback(() => setTaskFocusRequest(null), [])

  // What the screen shows, read when a frame arrives rather than captured, so
  // the stream is not reopened as it changes.
  const dashboardTaskIdsRef = useRef<ReadonlySet<string>>(new Set())
  // workspaces is null until GET /api/workspaces answers.
  const screenRef = useRef({ layer, workspaces: workspaces?.items ?? null, activeWorkspaceId: workspaces?.active ?? null, maximizedPaneId, revealPane, revealTask })
  screenRef.current = { layer, workspaces: workspaces?.items ?? null, activeWorkspaceId: workspaces?.active ?? null, maximizedPaneId, revealPane, revealTask }
  // The latest applied store, so a notification's click finds the task where it is then.
  const taskStoreRef = useRef<TaskEventChange['after'] | null>(null)

  // The task event stream (docs/backend/tasks/events.md#receiver): every
  // applied frame updates the attention and notifies the waits it starts that
  // the person cannot see, each wait_id once.
  const handleTaskEvent = useCallback(({ before, frame, after }: TaskEventChange) => {
    if (frame.type === 'snapshot') {
      const waitIds = new Set(frame.tasks.flatMap((task) => (task.wait_id ? [task.wait_id] : [])))
      notifiedWaits.retainOnly(waitIds)
      clearedWaits.retainOnly(waitIds)
    }
    const flags = attentionFromStore(after, clearedWaits)
    attentionTasksRef.current = flags
    setAttentionTasks(flags)
    taskStoreRef.current = after

    const screen = screenRef.current
    // Until the workspaces are loaded nothing can tell whether a wait is on
    // screen, so a wait starting then is not notified, and not recorded.
    const shownWorkspaces = screen.workspaces
    if (!shownWorkspaces) return
    for (const task of taskWaitStarts(before, frame, after)) {
      const waitId = task.wait_id
      if (!waitId || notifiedWaits.has(waitId) || clearedWaits.has(waitId)) continue
      const pane = findTaskPane(task, shownWorkspaces)
      const visible = isWaitVisible(task.id, pane, {
        browserActive: document.visibilityState === 'visible' && document.hasFocus(),
        layer: screen.layer,
        activeWorkspaceId: screen.activeWorkspaceId,
        maximizedPaneId: screen.maximizedPaneId,
        dashboardTaskIds: dashboardTaskIdsRef.current,
      })
      if (visible) continue
      const { title, body } = taskWaitNotification(task)
      const shown = showBrowserNotification(title, body, waitId, () => {
        // Where the task is shown now, not where it was when notified.
        const current = findTaskPane(taskStoreRef.current?.tasks.get(task.id) ?? task, screenRef.current.workspaces ?? [])
        if (current) screenRef.current.revealPane(current.workspaceId, current.paneId)
        else screenRef.current.revealTask(task.id)
      })
      if (shown) notifiedWaits.add(waitId)
    }
  }, [clearedWaits, notifiedWaits])

  const taskEvents = useTaskEvents(handleTaskEvent)

  // The codex permission waits marked Input given in this tab, from a pane or
  // from the dashboard, so neither offers or shows one the other answered.
  const dashboardGivenWaits = tasksState.inputGivenWaits
  const answeredWaits = useMemo<ReadonlySet<string>>(
    () => new Set([...givenWaits, ...(dashboardGivenWaits ?? [])]),
    [dashboardGivenWaits, givenWaits],
  )
  // A pane shows each other permission wait of a task it runs until the wait
  // ends, and none while the stream is lost and no wait is known.
  const approvalWaitsByPane = useMemo(() => {
    const byPane = new Map<string, TaskEventTask[]>()
    if (!taskEvents.store) return byPane
    for (const task of permissionWaitsFromStore(taskEvents.store, answeredWaits)) {
      const pane = findTaskPane(task, workspaces?.items ?? [])
      if (pane) byPane.set(pane.paneId, [...(byPane.get(pane.paneId) ?? []), task])
    }
    return byPane
  }, [answeredWaits, taskEvents.store, workspaces?.items])

  // The dashboard's state column comes from the stream for every task the
  // stream has, so a change shows as soon as it is published; the rest of a
  // task, and the stopped ones, come from the dashboard's own collection.
  const dashboardTasksState = useMemo(() => {
    const { store } = taskEvents
    if (taskEvents.status !== 'live' || !store || !tasksState.data) return tasksState
    return { ...tasksState, data: { ...tasksState.data, tasks: overlayTaskEvents(tasksState.data.tasks, store.tasks, answeredWaits) } }
  }, [answeredWaits, tasksState, taskEvents])
  const tasksWaiting = waitingCount(dashboardTasksState.data?.tasks ?? [])
  const handleListedTasksChange = useCallback((taskIds: ReadonlySet<string>) => {
    dashboardTaskIdsRef.current = taskIds
  }, [])
  useBrowserNotificationPermission()

  // Global command center palette shortcut: Cmd/Ctrl+Shift+K, deliberately
  // not plain Cmd/Ctrl+K (already bound in many shells/readline setups and
  // would collide with pane-local terminal input) — see docs/ui/agent-board.md's
  // Command center section. Registered on the capture phase so it reaches
  // this handler even when a terminal pane (which owns its own keydown
  // handling) currently has focus.
  //
  // Neither this nor the board's shortcut below opens anything while the task
  // dashboard is shown: both overlays live in the workspace layer, which is
  // inert then, so they would be drawn over the dashboard and take no input.
  useEffect(() => {
    if (!commandCenterEnabled || layer === 'tasks') return
    const handleKeyDown = (event: KeyboardEvent) => {
      const modifier = event.metaKey || event.ctrlKey
      if (modifier && event.shiftKey && event.key.toLowerCase() === 'k') {
        event.preventDefault()
        setIsCommandPaletteOpen((open) => !open)
      }
    }
    window.addEventListener('keydown', handleKeyDown, true)
    return () => window.removeEventListener('keydown', handleKeyDown, true)
  }, [commandCenterEnabled, layer])

  // Global agent board dashboard shortcut: Cmd/Ctrl+Shift+B, on the capture
  // phase for the same reason as the command palette's own Cmd/Ctrl+Shift+K
  // above — it must reach this handler even when a terminal pane currently
  // has focus. See docs/ui/agent-board.md's Dashboard section.
  useEffect(() => {
    if (!boardDashboardAvailable || layer === 'tasks') return
    const handleKeyDown = (event: KeyboardEvent) => {
      const modifier = event.metaKey || event.ctrlKey
      if (modifier && event.shiftKey && event.key.toLowerCase() === 'b') {
        event.preventDefault()
        setIsBoardDashboardOpen((open) => !open)
      }
    }
    window.addEventListener('keydown', handleKeyDown, true)
    return () => window.removeEventListener('keydown', handleKeyDown, true)
  }, [boardDashboardAvailable, layer])

  // The same reason from the other side: an overlay already open when the
  // dashboard appears is closed rather than left stranded above it.
  useEffect(() => {
    if (layer !== 'tasks') return
    setIsCommandPaletteOpen(false)
    setIsCommandHistoryOpen(false)
    setIsBoardDashboardOpen(false)
  }, [layer])

  // Layer switch: Cmd/Ctrl+Shift+<display.task_dashboard_shortcut>, on the
  // capture phase like the palette's and the board's shortcuts above, so it
  // still fires while a terminal pane has focus.
  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (isShortcut(event, taskShortcutKey)) {
        event.preventDefault()
        setLayer((current) => current === 'tasks' ? 'workspaces' : 'tasks')
      }
    }
    window.addEventListener('keydown', handleKeyDown, true)
    return () => window.removeEventListener('keydown', handleKeyDown, true)
  }, [taskShortcutKey])

  const handleAddSSHHost = useCallback(async (host: SSHConfigHost) => {
    setIsAddSSHHostSaving(true)
    setAddSSHHostError(null)
    try {
      await addSSHConfigHost(host)
      setIsAddSSHHostOpen(false)
    } catch (err) {
      setAddSSHHostError(err instanceof Error ? err.message : 'Failed to add host')
    } finally {
      setIsAddSSHHostSaving(false)
    }
  }, [addSSHConfigHost])

  const handleCreateDefaultPane = useCallback((targetPaneId: string, edge: 'right' | 'bottom') => {
    setCreatePaneError(null)
    void createPane(
      { id: generatePaneId(), type: 'local' },
      { type: 'pane-edge', targetPaneId, edge },
    ).catch((err) => {
      setCreatePaneError(err instanceof Error ? err.message : 'Something went wrong')
    })
  }, [createPane])

  const handleMovePane = useCallback((sourcePaneId: string, placement: MovePanePlacement) => {
    setMovePaneError(null)
    void movePane(sourcePaneId, placement).catch((err) => {
      setMovePaneError(err instanceof Error ? err.message : 'Something went wrong')
    })
  }, [movePane])

  const handleSelectWorkspacePaneSummary = useCallback((workspaceId: string, paneId: string) => {
    clearPaneAttention(paneId)
    clearWorkspaceAttention(workspaceId)
    setActivePaneId(paneId)
    setPendingFocusedPaneId(paneId)
    void setActiveWorkspace(workspaceId)
  }, [clearPaneAttention, clearWorkspaceAttention, setActiveWorkspace])

  // Opening a task from the dashboard: go to the pane it runs in (the pane
  // attached to its tmux session, or the local / ssh pane an agent outside
  // tmux was started from), or choose a workspace for a new pane that
  // attaches to its tmux session (`tmux new-session -A` attaches to the
  // running session).
  // The tmux sessions a pane is being created for. Until createPane resolves
  // and the workspaces carry the new pane, the task still reads as having
  // none, so a second Open would create a second pane attached to it.
  const [pendingOpen, setPendingOpen] = useState<{ pane: NonNullable<ReturnType<typeof paneConfigForTask>>; sessionKey?: string } | null>(null)
  const openingTaskSessionsRef = React.useRef(new Set<string>())

  const handleOpenTask = useCallback((task: Task, action: TaskOpenAction) => {
    if (action.kind === 'unavailable') return
    if (action.kind === 'goto') {
      setLayer('workspaces')
      setFlashPaneId(action.pane.paneId)
      handleSelectWorkspacePaneSummary(action.pane.workspaceId, action.pane.paneId)
      return
    }

    const pane = paneConfigForTask(task, generatePaneId())
    if (!pane) return
    const sessionKey = `${task.host}\u0000${pane.tmux_session}`
    if (openingTaskSessionsRef.current.has(sessionKey)) return
    setPendingOpen({ pane, sessionKey })
  }, [handleSelectWorkspacePaneSummary])

  // A host Open always makes a new pane, through the same destination picker.
  const handleOpenHost = useCallback((host: string, type: HostTerminalType, tmuxSession: string | undefined) => {
    const pane = paneConfigForHost(host, type, tmuxSession, generatePaneId())
    if (pane) setPendingOpen({ pane })
  }, [])

  const openInWorkspace = async (destination: WorkspaceDestination, onWorkspaceCreated: (id: string) => void) => {
    if (!pendingOpen) return
    const { pane, sessionKey } = pendingOpen
    if (sessionKey && openingTaskSessionsRef.current.has(sessionKey)) return
    if (sessionKey) openingTaskSessionsRef.current.add(sessionKey)
    try {
      const workspaceId = 'newName' in destination
        ? await createNamedWorkspace(destination.newName, onWorkspaceCreated) : destination.workspaceId
      await createPane(pane, { type: 'workspace-edge', edge: 'right' }, workspaceId)
      setPendingOpen(null)
      setLayer('workspaces')
      setActivePaneId(pane.id)
      setFlashPaneId(pane.id)
      setPendingFocusedPaneId(pane.id)
    } finally {
      if (sessionKey) openingTaskSessionsRef.current.delete(sessionKey)
    }
  }

  // While the dashboard covers the workspaces, nothing behind it can take
  // focus or keystrokes: a terminal that kept focus would otherwise receive
  // whatever is typed into the dashboard.
  useEffect(() => {
    const workspaceLayer = workspaceLayerRef.current
    if (!workspaceLayer) return
    if (layer === 'tasks') workspaceLayer.setAttribute('inert', '')
    else workspaceLayer.removeAttribute('inert')
  }, [layer])

  useEffect(() => {
    if (!flashPaneId) return
    const timeoutId = window.setTimeout(() => setFlashPaneId(null), TASK_PANE_FLASH_MS)
    return () => window.clearTimeout(timeoutId)
  }, [flashPaneId])

  useEffect(() => {
    if (!flashPaneId) return
    const pane = document.querySelector<HTMLElement>(`[data-pane-id="${escapeAttributeValue(flashPaneId)}"]`)
    pane?.classList.add('panemux-pane-task-flash')
    return () => pane?.classList.remove('panemux-pane-task-flash')
  }, [flashPaneId, workspaces])

  useEffect(() => {
    if (!pendingFocusedPaneId) return

    let cancelled = false
    let timeoutId: number | null = null

    const attemptFocus = (remainingAttempts: number) => {
      if (cancelled) return
      if (focusPaneSurface(pendingFocusedPaneId)) {
        setPendingFocusedPaneId(null)
        return
      }
      if (remainingAttempts <= 0) return
      timeoutId = window.setTimeout(() => attemptFocus(remainingAttempts - 1), 50)
    }

    attemptFocus(8)

    return () => {
      cancelled = true
      if (timeoutId !== null) window.clearTimeout(timeoutId)
    }
  }, [pendingFocusedPaneId, workspaces?.active])

  if (error) {
    return (
      <div style={{
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        height: '100%',
        color: '#f44747',
        fontFamily: TERMINAL_FONT_FAMILY,
        fontSize: '14px',
      }}>
        Failed to load layout: {error}
      </div>
    )
  }

  if (!layout) {
    return (
      <div style={{
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        height: '100%',
        color: '#555',
        fontFamily: TERMINAL_FONT_FAMILY,
        fontSize: '14px',
      }}>
        Loading…
      </div>
    )
  }

  return (
    <LayoutActionsContext.Provider value={{
      onSplit: splitPane,
      onCreatePaneBeside: handleCreateDefaultPane,
      onClose: closePane,
      onMaximize: setMaximizedPaneId,
      onSettings: (paneId: string) => {
        const pane = findPaneById(layout, paneId)
        if (pane) openSettings(pane)
      },
      onSwapPanes: swapPanes,
      onMovePaneToWorkspaceEdge: (sourcePaneId, edge) => {
        handleMovePane(sourcePaneId, { type: 'workspace-edge', edge })
      },
      onMovePaneBeside: (sourcePaneId, targetPaneId, edge) => {
        handleMovePane(sourcePaneId, { type: 'pane-edge', targetPaneId, edge })
      },
      maximizedPaneId,
      metadataVisible: layer === 'workspaces',
      dragSourcePaneId,
      setDragSourcePaneId,
      displayConfig: displayConfig ?? DEFAULT_DISPLAY,
      clearPaneAttention,
      hasPaneAttention: (paneId: string) => attentionPaneIds.has(paneId),
      approval: {
        waits: (paneId: string) => approvalWaitsByPane.get(paneId) ?? NO_APPROVAL_WAITS,
        inputGiven: markInputGiven,
        review: revealTask,
      },
      activePaneId,
      setActivePaneId,
    }}>
      <div style={{ position: 'relative', width: '100%', height: '100%' }}>
        <div
          ref={workspaceLayerRef}
          data-testid="workspace-layer"
          style={{
            position: 'relative',
            width: '100%',
            height: '100%',
            display: 'flex',
            flexDirection: workspaces?.tab_position === 'bottom'
              ? 'column-reverse'
              : workspaces?.tab_position === 'left'
                ? 'row'
                : workspaces?.tab_position === 'right'
                  ? 'row-reverse'
                  : 'column',
            backgroundColor: '#1a1b1e',
          }}
        >
          {workspaces && (
            <WorkspaceTabs
              workspaces={workspaces.items}
              activeWorkspaceId={workspaces.active}
              tabPosition={workspaces.tab_position}
              verticalBarWidth={workspaces.vertical_bar_width}
              dragSourcePaneId={dragSourcePaneId}
              onMovePaneToWorkspace={(sourcePaneId, workspaceId) => {
                handleMovePane(sourcePaneId, { type: 'workspace-tab', workspaceId })
                setDragSourcePaneId(null)
              }}
              onSelect={setActiveWorkspace}
              leading={(
                <button
                  type="button"
                  onClick={() => setLayer('tasks')}
                  aria-label={tasksWaiting > 0 ? `Tasks, ${tasksWaiting} waiting for input when last checked` : 'Tasks'}
                  title={`Task dashboard (${taskShortcut.label})`}
                  aria-keyshortcuts={taskShortcut.aria}
                  style={tasksButtonStyle}
                >
                  ← Tasks
                  {tasksWaiting > 0 && <span style={tasksBadgeStyle}>{tasksWaiting}</span>}
                </button>
              )}
              attentionWorkspaceIds={attentionWorkspaceIds}
              onClearAttention={clearWorkspaceAttention}
              workspaceSummaries={workspaceSummaries}
              onSelectPaneFromSummary={handleSelectWorkspacePaneSummary}
              onStartPaneDragFromSummary={setDragSourcePaneId}
              onEndPaneDragFromSummary={() => setDragSourcePaneId(null)}
              activePaneId={activePaneId}
              onAdd={addWorkspace}
              onRename={renameWorkspace}
              onTabPositionChange={setWorkspaceTabPosition}
              onVerticalBarWidthChange={setWorkspaceVerticalBarWidth}
              onDelete={(workspaceId) => {
                const workspace = workspaces.items.find((item) => item.id === workspaceId)
                if (!workspace) return
                setWorkspacePendingDelete({ id: workspace.id, title: workspace.title })
              }}
            />
          )}
          <div style={{ position: 'relative', flex: 1, minWidth: 0, minHeight: 0 }}>
            <SplitContainer layout={layout} onLayoutChange={updateSizes} />
            {createPaneError && (
              <div
                role="alert"
                style={{
                  position: 'absolute',
                  top: 12,
                  right: 12,
                  zIndex: 30,
                  maxWidth: 320,
                  padding: '8px 12px',
                  border: '1px solid #7f1d1d',
                  borderRadius: 6,
                  backgroundColor: '#2f1313',
                  color: '#fca5a5',
                  fontFamily: TERMINAL_FONT_FAMILY,
                  fontSize: '12px',
                  boxShadow: '0 8px 20px rgba(0, 0, 0, 0.35)',
                }}
              >
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'flex-start',
                    gap: 12,
                  }}
                >
                  <span style={{ flex: 1 }}>Failed to create terminal: {createPaneError}</span>
                  <button
                    type="button"
                    aria-label="Dismiss create terminal error"
                    onClick={() => setCreatePaneError(null)}
                    style={{
                      appearance: 'none',
                      border: 'none',
                      background: 'transparent',
                      color: '#fca5a5',
                      cursor: 'pointer',
                      fontFamily: TERMINAL_FONT_FAMILY,
                      fontSize: '12px',
                      lineHeight: 1,
                      padding: 0,
                    }}
                  >
                    ×
                  </button>
                </div>
              </div>
            )}
            {movePaneError && (
              <div
                role="alert"
                style={{
                  position: 'absolute',
                  top: createPaneError ? 72 : 12,
                  right: 12,
                  zIndex: 30,
                  maxWidth: 320,
                  padding: '8px 12px',
                  border: '1px solid #7f1d1d',
                  borderRadius: 6,
                  backgroundColor: '#2f1313',
                  color: '#fca5a5',
                  fontFamily: TERMINAL_FONT_FAMILY,
                  fontSize: '12px',
                  boxShadow: '0 8px 20px rgba(0, 0, 0, 0.35)',
                }}
              >
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'flex-start',
                    gap: 12,
                  }}
                >
                  <span style={{ flex: 1 }}>Failed to move terminal: {movePaneError}</span>
                  <button
                    type="button"
                    aria-label="Dismiss move error"
                    onClick={() => setMovePaneError(null)}
                    style={{
                      appearance: 'none',
                      border: 'none',
                      background: 'transparent',
                      color: '#fca5a5',
                      cursor: 'pointer',
                      fontFamily: TERMINAL_FONT_FAMILY,
                      fontSize: '12px',
                      lineHeight: 1,
                      padding: 0,
                    }}
                  >
                    ×
                  </button>
                </div>
              </div>
            )}
          </div>
          <PaneSettingsDialog
            isOpen={isOpen}
            pane={currentPane}
            sshConnectionNames={sshConnectionNames}
            saveError={saveError}
            isSaving={isSaving}
            onSave={saveSettings}
            onClose={closeSettings}
            onAddSSHHost={() => setIsAddSSHHostOpen(true)}
            onDetectShell={detectShell}
            onBrowseDirectories={browseDirectories}
          />
          <ConfirmDialog
            isOpen={workspacePendingDelete !== null}
            title="Delete workspace"
            message={`Delete workspace "${workspacePendingDelete?.title ?? ''}"? Its panes are closed with it.`}
            confirmLabel="Delete"
            isDestructive
            onConfirm={() => {
              const pending = workspacePendingDelete
              setWorkspacePendingDelete(null)
              if (pending) void deleteWorkspace(pending.id)
            }}
            onCancel={() => setWorkspacePendingDelete(null)}
          />
          <AddSSHHostDialog
            isOpen={isAddSSHHostOpen}
            isSaving={isAddSSHHostSaving}
            saveError={addSSHHostError}
            onSave={handleAddSSHHost}
            onClose={() => setIsAddSSHHostOpen(false)}
          />
          {(commandCenterEnabled || boardDashboardAvailable) && (
            <div style={{ position: 'absolute', bottom: 12, right: 12, zIndex: 20, display: 'flex', gap: '8px' }}>
              {commandCenterEnabled && (
                <button
                  type="button"
                  aria-label="Open command center history"
                  onClick={() => setIsCommandHistoryOpen(true)}
                  title="Command center history"
                  style={cornerButtonStyle}
                >
                  Command History
                </button>
              )}
              {boardDashboardAvailable && (
                <button
                  type="button"
                  aria-label="Open agent board"
                  onClick={() => setIsBoardDashboardOpen(true)}
                  title="Agent board"
                  style={cornerButtonStyle}
                >
                  Agent Board
                </button>
              )}
            </div>
          )}
          <CommandPalette
            isOpen={isCommandPaletteOpen && commandCenterEnabled}
            token={boardToken}
            boardPanes={boardPanes}
            onClose={() => setIsCommandPaletteOpen(false)}
          />
          <CommandHistoryPanel
            isOpen={isCommandHistoryOpen && commandCenterEnabled}
            token={boardToken}
            onClose={() => setIsCommandHistoryOpen(false)}
          />
          <BoardDashboardPanel
            isOpen={isBoardDashboardOpen && boardDashboardAvailable}
            token={boardToken}
            boardPanes={boardPanes}
            onClose={() => setIsBoardDashboardOpen(false)}
          />
        </div>
        {pendingOpen && workspaces && (
          <WorkspacePickerDialog workspaces={workspaces.items} active={workspaces.active}
            onOpen={openInWorkspace} onCancel={() => setPendingOpen(null)} />
        )}
        {layer === 'tasks' && (
          <TaskDashboard
            viewState={taskDashboardViewState}
            onViewStateChange={setTaskDashboardViewState}
            agentBoardEnabled={agentBoardEnabled}
            tasksState={dashboardTasksState}
            workspaces={workspaces?.items ?? []}
            onOpenTask={handleOpenTask}
            onOpenHost={handleOpenHost}
            onShowWorkspaces={() => setLayer('workspaces')}
            shortcut={taskShortcut}
            focusRequest={taskFocusRequest}
            onFocusRequestHandled={clearTaskFocusRequest}
            onListedTasksChange={handleListedTasksChange}
            live={taskEvents.status === 'live'}
          />
        )}
      </div>
    </LayoutActionsContext.Provider>
  )
}

// tag is the wait_id, so a notification of the same wait still shown is
// replaced rather than stacked. Reports whether one was shown.
function showBrowserNotification(title: string, body: string, tag: string, onClick: () => void): boolean {
  if (!('Notification' in window)) return false

  if (Notification.permission !== 'granted') return false

  const notification = new Notification(title, { body, tag })
  notification.onclick = () => {
    onClick()
    notification.close()
  }
  return true
}

function focusPaneSurface(paneId: string): boolean {
  const pane = document.querySelector<HTMLElement>(`[data-pane-id="${escapeAttributeValue(paneId)}"]`)
  if (!pane) return false

  pane.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  const focusTarget = pane.querySelector<HTMLElement>('.xterm-helper-textarea')
    ?? pane.querySelector<HTMLElement>('textarea, [tabindex]:not([tabindex="-1"]), button, input')
  if (!focusTarget) return false

  focusTarget.focus({ preventScroll: true })
  return document.activeElement === focusTarget
}

function escapeAttributeValue(value: string): string {
  if (typeof CSS !== 'undefined' && typeof CSS.escape === 'function') {
    return CSS.escape(value)
  }
  return value.replace(/\\/g, '\\\\').replace(/"/g, '\\"')
}

function collectPaneMetadata(
  layout: LayoutNode,
  workspaceId: string,
  workspaceTitle: string,
  metadata: Map<string, { paneTitle: string; workspaceId: string; workspaceTitle: string }>,
) {
  for (const pane of collectLeafPanes(layout)) {
    metadata.set(pane.id, {
      paneTitle: pane.title ?? pane.id,
      workspaceId,
      workspaceTitle,
    })
  }
}

// collectBoardPanes gathers every pane the config puts on the board, with
// the operator's own title for it when there is one — a column of raw pane
// IDs stops being readable as soon as there are more than a couple.
function collectBoardPanes(items: Workspace[]): BoardPaneRef[] {
  const panes: BoardPaneRef[] = []

  const walk = (child: LayoutChild) => {
    if (child.pane) panes.push({ id: child.pane.id, title: child.pane.title })
    for (const nested of child.children ?? []) walk(nested)
  }
  for (const workspace of items) {
    for (const child of workspace.layout.children) walk(child)
  }

  return panes
}

function collectWorkspacePaneSummaries(
  children: LayoutChild[],
  sessionsById: Record<string, SessionInfo>,
  gitInfoById: Record<string, GitInfo>,
  attentionPaneIds: ReadonlySet<string>,
): WorkspacePaneSummary[] {
  const panes: WorkspacePaneSummary[] = []

  for (const child of children) {
    collectChildPaneSummaries(child, sessionsById, gitInfoById, attentionPaneIds, panes)
  }

  return panes
}

function collectChildPaneSummaries(
  child: LayoutChild,
  sessionsById: Record<string, SessionInfo>,
  gitInfoById: Record<string, GitInfo>,
  attentionPaneIds: ReadonlySet<string>,
  panes: WorkspacePaneSummary[],
) {
  if (child.pane) {
    const session = sessionsById[child.pane.id]
    const gitInfo = gitInfoById[child.pane.id]
    const state = session?.state === 'connecting' || !session ? 'pending' : session.state
    panes.push({
      id: child.pane.id,
      title: child.pane.title ?? session?.title ?? child.pane.id,
      type: child.pane.type,
      state,
      connection: child.pane.connection,
      repo: gitInfo?.repo,
      branch: gitInfo?.branch,
      prNumber: gitInfo?.pr_number,
      attention: attentionPaneIds.has(child.pane.id),
    })
    return
  }

  if (!child.children?.length) return

  for (const nestedChild of child.children) {
    collectChildPaneSummaries(nestedChild, sessionsById, gitInfoById, attentionPaneIds, panes)
  }
}
