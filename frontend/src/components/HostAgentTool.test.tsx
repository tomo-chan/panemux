import { render, screen, waitFor, fireEvent } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { HostAgentTool } from './HostAgentTool'

afterEach(() => vi.unstubAllGlobals())

it('shows fallback reasons and sends only the fixed agent stop/remove actions', async () => {
  const fetchMock = vi.fn().mockResolvedValue({
    ok: true, json: async () => ({ status: 'installed', version: 'dev', error: 'SSH exec fallback: forwarding refused' }),
  })
  vi.stubGlobal('fetch', fetchMock)
  render(<HostAgentTool host="build" />)
  await screen.findByText('SSH exec fallback: forwarding refused')
  expect(screen.getByText(/Stop disables observation in this panemux process only/)).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Enable host agent on build' }))
  await waitFor(() => expect(fetchMock).toHaveBeenCalledWith('/api/hosts/agent', expect.objectContaining({
    body: JSON.stringify({ host: 'build', action: 'enable' }),
  })))
  await waitFor(() => expect(screen.getByRole('button', { name: 'Stop host agent on build' })).toBeEnabled())
  fireEvent.click(screen.getByRole('button', { name: 'Stop host agent on build' }))
  await waitFor(() => expect(fetchMock).toHaveBeenCalledWith('/api/hosts/agent', expect.objectContaining({
    body: JSON.stringify({ host: 'build', action: 'stop' }),
  })))
  await waitFor(() => expect(screen.getByRole('button', { name: 'Remove host agent on build' })).toBeEnabled())
  fireEvent.click(screen.getByRole('button', { name: 'Remove host agent on build' }))
  await waitFor(() => expect(fetchMock).toHaveBeenCalledWith('/api/hosts/agent', expect.objectContaining({
    body: JSON.stringify({ host: 'build', action: 'remove' }),
  })))
})

it('shows the stream’s agent answer while making the menu’s one fresh check', async () => {
  const fetchMock = vi.fn().mockResolvedValue({
    ok: true, json: async () => ({ status: 'missing' }),
  })
  vi.stubGlobal('fetch', fetchMock)
  render(<HostAgentTool host="build" streamState={{ status: 'installed', version: 'dev' }} />)

  expect(await screen.findByText('Installed dev')).toBeInTheDocument()
  expect(fetchMock).toHaveBeenCalledTimes(1)
  expect(fetchMock).toHaveBeenCalledWith('/api/hosts/agent?host=build', undefined)
})

it('lets the management answer replace the stream answer it superseded', async () => {
  const fetchMock = vi.fn()
    .mockResolvedValueOnce({ ok: true, json: async () => ({ status: 'missing' }) })
    .mockResolvedValueOnce({ ok: true, json: async () => ({ status: 'installed', version: 'dev' }) })
  vi.stubGlobal('fetch', fetchMock)
  render(<HostAgentTool host="build" streamState={{ status: 'missing' }} />)

  fireEvent.click(await screen.findByRole('button', { name: 'Install Host agent on build' }))

  expect(await screen.findByText('Installed dev')).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Stop host agent on build' })).toBeInTheDocument()
})
