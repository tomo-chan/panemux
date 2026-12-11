import React, { useCallback, useContext, useEffect, useRef, useState } from 'react'
import { DisplayConfig, PaneConfig } from '../types'
import { useTerminal } from '../hooks/useTerminal'
import { useGitInfo } from '../hooks/useGitInfo'
import { usePaneUrlOpen, type UrlOpenSource } from '../hooks/usePaneUrlOpen'
import { usePreview } from '../hooks/usePreview'
import { paneSplitKey } from '../utils/preview'
import type { PaneEdge } from '../utils/layoutTree'
import { PaneHeader } from './PaneHeader'
import { PaneStatusBar } from './PaneStatusBar'
import { PaneApprovalNotice } from './PaneApprovalNotice'
import { PaneUrlOpenNotice } from './PaneUrlOpenNotice'
import { PreviewSplit } from './PreviewSplit'
import { LayoutActionsContext } from './SplitContainer'
import { apiFetch } from '../utils/auth'

const DEFAULT_DISPLAY: DisplayConfig = { show_header: true, show_status_bar: true }
export const PANE_DROP_ZONE_RATIO = 0.5

interface TerminalPaneProps {
  pane: PaneConfig
}

export const TerminalPane: React.FC<TerminalPaneProps> = ({ pane }) => {
  // The body holds the terminal and, when one is open, its preview; it is
  // what a dragged pane drops onto. The terminal's own container is xterm's.
  const bodyRef = useRef<HTMLDivElement | null>(null)
  const [containerEl, setContainerEl] = React.useState<HTMLElement | null>(null)
  const [hoverEdge, setHoverEdge] = useState<PaneEdge | null>(null)

  const setRef = useCallback((el: HTMLDivElement | null) => {
    setContainerEl(el)
  }, [])

  const ctx = useContext(LayoutActionsContext)
  const displayConfig = ctx?.displayConfig ?? DEFAULT_DISPLAY
  const hasAttention = ctx?.hasPaneAttention(pane.id) ?? false
  const approval = ctx?.approval
  const approvalWaits = approval?.waits(pane.id) ?? []
  const isActivePane = ctx?.activePaneId === pane.id
  const isDragSource = ctx?.dragSourcePaneId === pane.id
  const dragActive = Boolean(ctx?.dragSourcePaneId)
  const gitInfoEnabled = ctx?.metadataVisible !== false && (!ctx?.maximizedPaneId || ctx.maximizedPaneId === pane.id)

  const { gitInfo, refreshIfStale, refreshNow } = useGitInfo(pane.id, gitInfoEnabled)
  // Paths and localhost URLs open in the split preview (issues #385 and
  // #386): in a pane on an SSH host, a path is read from that host and a
  // localhost URL is that host's, reached through its relay (issue #387).
  // usePreview needs the terminal's connection, so the terminal and the URL
  // opener are handed stable callbacks that reach it through a ref.
  const previewRef = useRef<{ open: (path: string) => void; openUrl: (url: string) => void } | null>(null)
  const remote = pane.type === 'ssh' || pane.type === 'ssh_tmux'
  const openPreviewPath = useCallback((path: string) => previewRef.current?.open(path), [])
  const openPreviewUrl = useCallback((url: string) => previewRef.current?.openUrl(url), [])
  // The URL opener needs the terminal's connection too, so the terminal's
  // URL callbacks reach it through a ref as well.
  const urlOpenRef = useRef<ReturnType<typeof usePaneUrlOpen> | null>(null)
  const openLink = useCallback((url: string) => urlOpenRef.current?.openUrl(url), [])
  const requestOpen = useCallback(
    (url: string, source?: UrlOpenSource) => urlOpenRef.current?.requestOpen(url, source),
    [],
  )

  const { handleResize, connected, dims, sessionState, reconnectFailed, restartSession, synchronizing } = useTerminal({
    sessionId: pane.id,
    container: containerEl,
    deliveryEnabled: gitInfoEnabled,
    repoURL: gitInfo.repo_url,
    onInteraction: refreshIfStale,
    onLinkActivate: openLink,
    onBrowserOpenRequest: requestOpen,
    onPreviewPath: openPreviewPath,
  })
  const terminalLive = connected && sessionState === 'running'
  const preview = usePreview(pane.id, terminalLive, remote)
  previewRef.current = preview
  // Preview is offered only while the preview can open. Open keeps the tab
  // and the OAuth callback forward, on an SSH host as everywhere.
  const urlOpen = usePaneUrlOpen(pane.id, { previewUrl: terminalLive ? openPreviewUrl : undefined })
  urlOpenRef.current = urlOpen

  // Observe resize events for this pane
  useEffect(() => {
    if (!containerEl) return
    const observer = new ResizeObserver(() => {
      handleResize()
    })
    observer.observe(containerEl)
    return () => observer.disconnect()
  }, [containerEl, handleResize])

  const handleOpenVSCode = useCallback(() => {
    void refreshNow()
    apiFetch(`/api/sessions/${pane.id}/open-vscode`, { method: 'POST' })
      .catch((err) => console.error('open-vscode failed:', err))
  }, [pane.id, refreshNow])

  const handleDragStart = useCallback((e: React.DragEvent) => {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', pane.id)
    ctx?.setDragSourcePaneId(pane.id)
  }, [ctx, pane.id])

  const handleDragEnd = useCallback(() => {
    ctx?.setDragSourcePaneId(null)
    setHoverEdge(null)
  }, [ctx])

  const handleMoveHandleMouseDown = useCallback((e: React.MouseEvent) => {
    if (e.button !== 0) return
    e.preventDefault()
    ctx?.setDragSourcePaneId(pane.id)
  }, [ctx, pane.id])

  useEffect(() => {
    if (!isDragSource) return

    const previousCursor = document.body.style.cursor
    document.body.style.cursor = 'grabbing'

    const handleMouseUp = () => {
      ctx?.setDragSourcePaneId(null)
      setHoverEdge(null)
    }

    window.addEventListener('mouseup', handleMouseUp)
    return () => {
      document.body.style.cursor = previousCursor
      window.removeEventListener('mouseup', handleMouseUp)
    }
  }, [ctx, isDragSource])

  const handleEdgeDrop = useCallback((edge: PaneEdge) => {
    const sourceId = ctx?.dragSourcePaneId
    if (!sourceId || sourceId === pane.id) return
    ctx?.onMovePaneBeside(sourceId, pane.id, edge)
    ctx?.setDragSourcePaneId(null)
    setHoverEdge(null)
  }, [ctx, pane.id])

  const updateHoverEdge = useCallback((clientX: number, clientY: number) => {
    if (!bodyRef.current || !ctx?.dragSourcePaneId || ctx.dragSourcePaneId === pane.id) return
    const rect = bodyRef.current.getBoundingClientRect()
    setHoverEdge(resolvePaneDropEdge(rect, clientX, clientY))
  }, [ctx?.dragSourcePaneId, pane.id])

  return (
    <div
      data-pane-id={pane.id}
      className={hasAttention ? 'panemux-pane-attention' : undefined}
      data-attention={hasAttention ? 'true' : undefined}
      data-active-pane={isActivePane ? 'true' : undefined}
      onMouseDown={() => {
        ctx?.clearPaneAttention(pane.id)
        ctx?.setActivePaneId(pane.id)
        void refreshIfStale()
      }}
      onFocusCapture={() => {
        ctx?.clearPaneAttention(pane.id)
        ctx?.setActivePaneId(pane.id)
        void refreshIfStale()
      }}
      style={{
        display: 'flex',
        flexDirection: 'column',
        width: '100%',
        height: '100%',
        overflow: 'hidden',
        backgroundColor: '#1a1b1e',
        outline: hasAttention
          ? '2px solid rgba(244, 191, 79, 0.95)'
          : isActivePane
            ? '2px solid rgba(137, 196, 244, 0.92)'
            : 'none',
        outlineOffset: '-2px',
        opacity: isDragSource ? 0.38 : 1,
        transform: isDragSource ? 'scale(0.985)' : 'scale(1)',
        boxShadow: isDragSource
          ? '0 14px 36px rgba(0, 0, 0, 0.32)'
          : isActivePane
            ? '0 0 0 1px rgba(137, 196, 244, 0.35), 0 10px 24px rgba(0, 0, 0, 0.18)'
            : 'none',
        transition: 'opacity 0.15s ease, transform 0.15s ease, box-shadow 0.15s ease, outline-color 0.15s ease',
      }}
    >
      <PaneHeader
        pane={pane}
        connected={connected}
        synchronizing={synchronizing}
        displayConfig={displayConfig}
        isMaximized={ctx?.maximizedPaneId === pane.id}
        isDragging={isDragSource}
        gitInfo={gitInfo}
        onSplit={(direction) => ctx?.onSplit(pane.id, direction)}
        onCreateDefaultPane={(edge) => ctx?.onCreatePaneBeside(pane.id, edge)}
        onClose={() => ctx?.onClose(pane.id)}
        onMaximize={() => ctx?.onMaximize(ctx.maximizedPaneId === pane.id ? null : pane.id)}
        onSettings={() => ctx?.onSettings(pane.id)}
        onOpenVSCode={handleOpenVSCode}
        moveHandleProps={{ onDragStart: handleDragStart, onDragEnd: handleDragEnd, onMouseDown: handleMoveHandleMouseDown }}
      />
      {approval && approvalWaits.length > 0 && (
        <PaneApprovalNotice
          // A new wait starts with no failure shown.
          key={approvalWaits[0].wait_id}
          waits={approvalWaits.length}
          onInputGiven={async () => {
            const clicked = document.activeElement
            const failure = await approval.inputGiven(approvalWaits[0])
            // The strip goes, and its button with the focus: the terminal takes
            // the keys again, unless the person went elsewhere meanwhile.
            const stayed = document.activeElement === clicked || document.activeElement === document.body
            if (!failure && stayed) bodyRef.current?.querySelector<HTMLElement>('.xterm-helper-textarea')?.focus()
            return failure
          }}
          onReview={() => approval.review(approvalWaits[0].id)}
        />
      )}
      <div
        ref={bodyRef}
        data-pane-body=""
        style={{
          flex: 1,
          minHeight: 0,
          display: 'flex',
          overflow: 'hidden',
          position: 'relative',
        }}
        onDragOver={(e) => {
          if (!ctx?.dragSourcePaneId || ctx.dragSourcePaneId === pane.id) return
          e.preventDefault()
          e.dataTransfer.dropEffect = 'move'
          updateHoverEdge(e.clientX, e.clientY)
        }}
        onDragLeave={() => setHoverEdge(null)}
        onDrop={(e) => {
          e.preventDefault()
          const rect = bodyRef.current?.getBoundingClientRect()
          const edge = rect ? resolvePaneDropEdge(rect, e.clientX, e.clientY) : hoverEdge
          if (edge) handleEdgeDrop(edge)
        }}
        onMouseMove={(e) => {
          if (!ctx?.dragSourcePaneId || ctx.dragSourcePaneId === pane.id || (e.buttons & 1) !== 1) return
          updateHoverEdge(e.clientX, e.clientY)
        }}
        onMouseLeave={() => setHoverEdge(null)}
        onMouseUp={(e) => {
          if (!ctx?.dragSourcePaneId || ctx.dragSourcePaneId === pane.id) return
          const edge = resolvePaneDropEdge(e.currentTarget.getBoundingClientRect(), e.clientX, e.clientY)
          handleEdgeDrop(edge)
        }}
      >
        <PreviewSplit
          splitKey={paneSplitKey(pane.id)}
          view={preview.view}
          terminal={
            <>
              <div ref={setRef} style={{ overflow: 'hidden', padding: '4px' }} />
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
        {dragActive && !isDragSource && hoverEdge && (
          <div
            data-pane-drop-preview={hoverEdge}
            style={dropZoneStyle(hoverEdge, true)}
          />
        )}
        {(sessionState === 'exited' || (sessionState === 'disconnected' && reconnectFailed)) && (
          <div style={{
            position: 'absolute',
            inset: 0,
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            backgroundColor: 'rgba(0, 0, 0, 0.6)',
            zIndex: 10,
          }}>
            <button
              onClick={restartSession}
              style={{
                padding: '6px 18px',
                backgroundColor: '#3f3f46',
                color: '#d4d4d4',
                border: '1px solid #52525b',
                borderRadius: '4px',
                fontSize: '13px',
                cursor: 'pointer',
              }}
            >
              {sessionState === 'exited' ? 'Restart Session' : 'Reconnect Session'}
            </button>
          </div>
        )}
      </div>
      <PaneStatusBar
        pane={pane}
        displayConfig={displayConfig}
        cols={dims?.cols}
        rows={dims?.rows}
      />
    </div>
  )
}

export function dropZoneStyle(edge: PaneEdge, active: boolean): React.CSSProperties {
  const common: React.CSSProperties = {
    position: 'absolute',
    zIndex: 8,
    backgroundColor: active ? 'rgba(86, 156, 214, 0.24)' : 'transparent',
    boxShadow: active ? 'inset 0 0 0 1px rgba(137, 196, 244, 0.45)' : 'none',
    transition: 'background-color 0.15s ease, box-shadow 0.15s ease',
    pointerEvents: 'none',
  }

  switch (edge) {
    case 'top':
      return { ...common, top: 0, left: 0, right: 0, height: `${PANE_DROP_ZONE_RATIO * 100}%` }
    case 'bottom':
      return { ...common, bottom: 0, left: 0, right: 0, height: `${PANE_DROP_ZONE_RATIO * 100}%` }
    case 'left':
      return { ...common, top: 0, bottom: 0, left: 0, width: `${PANE_DROP_ZONE_RATIO * 100}%` }
    case 'right':
      return { ...common, top: 0, bottom: 0, right: 0, width: `${PANE_DROP_ZONE_RATIO * 100}%` }
  }
}

export function resolvePaneDropEdge(rect: DOMRect | Pick<DOMRect, 'left' | 'top' | 'width' | 'height'>, clientX: number, clientY: number): PaneEdge {
  const relativeX = (clientX - rect.left) / rect.width
  const relativeY = (clientY - rect.top) / rect.height
  const distanceLeft = relativeX
  const distanceRight = 1 - relativeX
  const distanceTop = relativeY
  const distanceBottom = 1 - relativeY
  const shortestDistance = Math.min(distanceLeft, distanceRight, distanceTop, distanceBottom)

  if (shortestDistance === distanceTop) return 'top'
  if (shortestDistance === distanceBottom) return 'bottom'
  if (shortestDistance === distanceLeft) return 'left'
  return 'right'
}
