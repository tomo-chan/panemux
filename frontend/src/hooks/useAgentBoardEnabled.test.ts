import { renderHook, waitFor } from '@testing-library/react'
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { useAgentBoardEnabled } from './useAgentBoardEnabled'

describe('useAgentBoardEnabled', () => {
  beforeEach(() => {
    vi.stubGlobal('fetch', vi.fn())
    localStorage.setItem('panemux.token', 'sekret')
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    localStorage.clear()
  })

  it('is false before the response arrives', () => {
    vi.mocked(fetch).mockReturnValue(new Promise(() => {}))
    const { result } = renderHook(() => useAgentBoardEnabled())
    expect(result.current).toBe(false)
  })

  it.each([true, false])('reports agent_board_enabled %s from the server', async (enabled) => {
    vi.mocked(fetch).mockResolvedValue({ ok: true, json: async () => ({ agent_board_enabled: enabled }) } as Response)
    const { result } = renderHook(() => useAgentBoardEnabled())
    await waitFor(() => expect(fetch).toHaveBeenCalledWith('/api/session', expect.anything()))
    await waitFor(() => expect(result.current).toBe(enabled))
  })

  it('stays false when the request fails, and sends the token', async () => {
    vi.mocked(fetch).mockResolvedValue({ ok: false, json: async () => ({}) } as Response)
    const { result } = renderHook(() => useAgentBoardEnabled())
    await waitFor(() => expect(fetch).toHaveBeenCalledWith('/api/session', expect.anything()))
    const init = vi.mocked(fetch).mock.calls[0][1] as RequestInit
    expect(new Headers(init.headers).get('Authorization')).toBe('Bearer sekret')
    expect(result.current).toBe(false)
  })
})
