import React, { useCallback, useEffect, useState } from 'react'
import { AgmsgToolSchema } from '../schemas'
import { postTaskAction, requestTaskAction } from '../hooks/useTasks'
import type { AgmsgTool } from '../schemas'
import { HostToolItem } from './HostToolItem'

const definition = {
  id: 'panemux-agent', title: 'Host agent',
  absent: () => 'Not installed',
  outdated: 'Update required for this panemux version',
  consent: 'Installs a user-owned observation agent. SSH exec remains available when the agent cannot be used.',
  installedNotice: 'Starts on demand and exits five minutes after its last client disconnects.',
  autoUpdatedNotice: '',
}

export const HostAgentTool: React.FC<{ host: string; streamState?: AgmsgTool }> = ({ host, streamState }) => {
  const [state, setState] = useState<AgmsgTool | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  // A management response is newer than the stream answer the action started
  // from; the next stream frame replaces it.
  const [managed, setManaged] = useState<AgmsgTool | null>(null)
  useEffect(() => {
    setManaged(null)
  }, [streamState])
  const load = useCallback(async (target: string) => {
    const result = await requestTaskAction(`/api/hosts/agent?host=${encodeURIComponent(target)}`, undefined, AgmsgToolSchema)
    if (result.ok) setState(result.launched)
    return result
  }, [])
  const install = useCallback(async (target: string) => {
    const result = await postTaskAction('/api/hosts/agent', { host: target, action: 'install' }, AgmsgToolSchema)
    if (result.ok) {
      setManaged(result.launched)
      setState(result.launched)
    }
    return result
  }, [])
  const manage = async (action: 'stop' | 'remove' | 'install' | 'enable') => {
    setBusy(true)
    setError(null)
    const result = await postTaskAction('/api/hosts/agent', { host, action }, AgmsgToolSchema)
    if (result.ok) {
      setManaged(result.launched)
      setState(result.launched)
    } else setError(result.error)
    setBusy(false)
  }
  const shown = managed ?? streamState ?? state
  return <div>
    <HostToolItem tool={definition} host={host} label={host || 'Local'} load={load} install={install} observed={shown ?? undefined} />
    {shown?.error && shown.status !== 'unknown' && shown.status !== 'invalid' && <div role="status">{shown.error}</div>}
    {shown && shown.status !== 'missing' && shown.status !== 'unknown' && shown.status !== 'invalid' && <div>
      {shown.status === 'installed' && <button type="button" className="td-btn td-btn-sm" disabled={busy}
        aria-label={`Update host agent on ${host || 'Local'}`} onClick={() => void manage('install')}>Update</button>}
      {shown.status === 'installed' && <button type="button" className="td-btn td-btn-sm" disabled={busy}
        aria-label={`Enable host agent on ${host || 'Local'}`} onClick={() => void manage('enable')}>Enable</button>}
      <button type="button" className="td-btn td-btn-sm" disabled={busy}
        aria-label={`Stop host agent on ${host || 'Local'}`} onClick={() => void manage('stop')}>Stop</button>
      <button type="button" className="td-btn td-btn-sm" disabled={busy}
        aria-label={`Remove host agent on ${host || 'Local'}`} onClick={() => void manage('remove')}>Remove</button>
    </div>}
    <div className="td-muted">Stop disables observation in this panemux process only. Enable resumes it without reinstalling.</div>
    {error && <div role="alert">{error}</div>}
  </div>
}
