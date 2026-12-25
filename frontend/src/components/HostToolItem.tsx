import React, { useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { AgmsgTool, CodexHook, CodexHookAuto as HostToolAuto } from '../schemas'
import type { TaskActionResult } from '../hooks/useTasks'

export type HostToolState = AgmsgTool & Omit<CodexHook, 'status'>

export interface HostToolItemProps {
  tool: ToolDefinition

  host: string
  /** The host's name as the menu shows it. */
  label?: string
  load: (host: string) => Promise<TaskActionResult<HostToolState>>
  install: (host: string) => Promise<TaskActionResult<HostToolState>>
  setAuto?: (host: string, enabled: boolean) => Promise<TaskActionResult<HostToolAuto>>
  /** The item is all the menu has: a host without the tool says so. */
  alone?: boolean
  /** The newest state held outside the item: the stream's answer, or a fresh management response. */
  observed?: HostToolState
}

type Phase =
  | { phase: 'loading' }
  | { phase: 'ready'; hook: HostToolState }
  | { phase: 'failed'; error: string }

export const HostToolItem: React.FC<HostToolItemProps> = ({ tool, host, label = host, load, install, setAuto, alone = false, observed }) => {
  const [state, setState] = useState<Phase>({ phase: 'loading' })
  const [installing, setInstalling] = useState(false)
  const [installed, setInstalled] = useState(false)
  const [installError, setInstallError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)
  // A management response is newer than the stream answer the action started
  // from. It wins until the stream's own replacement arrives, so a lost stream
  // cannot keep the action's result invisible.
  const [fresh, setFresh] = useState<HostToolState | null>(null)
  // An answer that arrives after the menu closed is dropped.
  const mounted = useRef(false)
  const loadGeneration = useRef(0)
  const observedRef = useRef(observed)

  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])

  useLayoutEffect(() => {
    observedRef.current = observed
    setFresh(null)
  }, [observed])

  // Opening the menu makes one fresh check: the stream carries materialized
  // answers rather than continuous probing. While the menu stays open, the
  // stream's frames are the refresh mechanism.
  useEffect(() => {
    const generation = ++loadGeneration.current
    void load(host).then((result) => {
      if (!mounted.current || loadGeneration.current !== generation) return
      setState(result.ok ? { phase: 'ready', hook: result.launched } : { phase: 'failed', error: result.error })
    })
    return () => {
      if (loadGeneration.current === generation) loadGeneration.current += 1
    }
  }, [host, load])

  const run = () => {
    setInstalling(true)
    setInstallError(null)
    void install(host).then((result) => {
      if (!mounted.current) return
      setInstalling(false)
      if (result.ok) {
        setFresh(result.launched)
        setState({ phase: 'ready', hook: result.launched })
        setInstalled(true)
      } else {
        setInstallError(result.error)
      }
    })
  }

  const toggleAuto = (hook: HostToolState) => {
    if (!setAuto) return
    const startedObserved = observed
    setSaving(true)
    setSaveError(null)
    void setAuto(host, !hook.auto_update).then((result) => {
      if (!mounted.current) return
      if (!result.ok) {
        setSaving(false)
        setSaveError(result.error)
        return
      }
      const currentObserved = observedRef.current
      let base = hook
      if (currentObserved !== startedObserved) {
        if (!currentObserved) {
          setSaving(false)
          return
        }
        base = currentObserved
      }
      const next = { ...base, auto_update: result.launched.auto_update }
      setFresh(next)
      setState({ phase: 'ready', hook: next })
      setSaving(false)
    })
  }

  const localHook = state.phase === 'ready' ? state.hook : null
  const hook = fresh ?? observed ?? localHook
  if (hook?.status === 'absent' && !alone) return null

  let detail: React.ReactNode
  let action: string | null = null
  if (!hook) {
    detail = state.phase === 'failed'
      ? <span className="td-muted">Not checked: {state.error}</span>
      : <span className="td-muted">Checking…</span>
  } else {
    switch (hook.status) {
      case 'absent':
        detail = <span className="td-muted">{tool.absent(label)}</span>
        break
      case 'missing':
        detail = <span className="td-muted">Not installed</span>
        action = 'Install'
        break
      case 'outdated':
        detail = <span className="td-muted">{tool.outdated}</span>
        action = 'Update'
        break
      case 'installed':
        detail = <span className="td-host-menu-installed">Installed{hook.version ? ` ${hook.version}` : ''}</span>
        break
      case 'newer':
        detail = <span role="status">{hook.version} is newer than panemux’s tested version; kept unchanged.</span>
        break
      case 'invalid':
        detail = (
          <span role="alert" data-tone="error">
            Cannot install: {hook.error}
          </span>
        )
        break
      default:
        detail = <span className="td-muted">Not checked: {hook.error}</span>
    }
  }

  return (
    <fieldset className="td-host-menu-codex" aria-label={tool.title}>
      <div className="td-host-menu-codex-row">
        <span>{tool.title}</span>
        {action && (
          <button
            type="button"
            className="td-btn td-btn-sm"
            aria-label={`${action} ${tool.title} on ${label}`}
            disabled={installing || saving}
            onClick={run}
          >
            {installing ? 'Installing…' : action}
          </button>
        )}
      </div>
      <div className="td-host-menu-codex-detail">{detail}</div>
      {(action || (setAuto && tool.autoScope === 'global')) && tool.consent && <div className="td-muted">{tool.consent}</div>}
      {setAuto && hook && (tool.autoScope === 'global' || hook.status === 'missing' || hook.status === 'outdated' || hook.status === 'installed') && (
        <label className="td-host-menu-codex-auto">
          <input
            type="checkbox"
            checked={hook.auto_update ?? false}
            disabled={saving || installing || !!hook.auto_settings_error}
            onChange={() => toggleAuto(hook)}
          />
          Update automatically{tool.autoScope === 'global' ? ' (all hosts)' : ''}
        </label>
      )}
      {hook?.auto_updated && !installed && (
        <div role="status" className="td-muted">
          {tool.autoUpdatedNotice}
        </div>
      )}
      {hook?.auto_error && (
        <div role="alert" data-tone="error">
          Could not update automatically: {hook.auto_error}
        </div>
      )}
      {hook?.auto_settings_error && (
        <div role="alert" data-tone="error">
          Could not read the setting: {hook.auto_settings_error}
        </div>
      )}
      {saveError && (
        <div role="alert" data-tone="error">
          Could not save: {saveError}
        </div>
      )}
      {installed && (
        <div role="status" className="td-muted">
          {tool.installedNotice}
        </div>
      )}
      {installError && (
        <div role="alert" data-tone="error">
          Could not install: {installError}
        </div>
      )}
    </fieldset>
  )
}

// Tool-specific copy is supplied by the adapter, while menu behavior is shared.
export interface ToolDefinition {
  autoScope?: 'global' | 'host'
  consent?: string
  id: string
  title: string
  absent: (label: string) => string
  outdated: string
  installedNotice: string
  autoUpdatedNotice: string
}
