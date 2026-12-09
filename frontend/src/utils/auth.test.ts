import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AUTH_TOKEN_KEY, apiFetch, authToken, consumeLoginFragment, wsProtocols } from './auth'

const CODE = '0123456789abcdef0123456789abcdef'

describe('auth', () => {
  beforeEach(() => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{}')))
    window.history.replaceState(null, '', '/')
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    localStorage.clear()
    window.history.replaceState(null, '', '/')
  })

  it('passes a request through unchanged without a token', async () => {
    await apiFetch('/api/layout')
    await apiFetch('/api/layout', { method: 'PUT' })
    expect(vi.mocked(fetch).mock.calls).toEqual([['/api/layout'], ['/api/layout', { method: 'PUT' }]])
    expect(wsProtocols()).toEqual([])
  })

  it('adds the bearer token and keeps the caller headers', async () => {
    localStorage.setItem(AUTH_TOKEN_KEY, 'tok')
    await apiFetch('/api/layout', { method: 'PUT', headers: { 'Content-Type': 'application/json' } })
    const [, init] = vi.mocked(fetch).mock.calls[0] as [string, RequestInit]
    const headers = new Headers(init.headers)
    expect(init.method).toBe('PUT')
    expect(headers.get('Authorization')).toBe('Bearer tok')
    expect(headers.get('Content-Type')).toBe('application/json')
    expect(wsProtocols()).toEqual(['tok'])
  })

  it('reads no token when storage throws', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('denied') })
    expect(authToken()).toBe('')
    vi.restoreAllMocks()
  })

  it('ignores a page without a login fragment', async () => {
    window.history.replaceState(null, '', '/#other')
    expect(await consumeLoginFragment()).toBe(false)
    expect(fetch).not.toHaveBeenCalled()
    expect(window.location.hash).toBe('#other')
  })

  it('trades the code for the token and strips the fragment', async () => {
    vi.mocked(fetch).mockResolvedValue(new Response(JSON.stringify({ token: 'tok' })))
    window.history.replaceState(null, '', '/?x=1#login=' + CODE)

    expect(await consumeLoginFragment()).toBe(true)

    expect(vi.mocked(fetch).mock.calls[0][0]).toBe('/api/auth/exchange')
    expect(JSON.parse(String((vi.mocked(fetch).mock.calls[0][1] as RequestInit).body))).toEqual({ code: CODE })
    expect(localStorage.getItem(AUTH_TOKEN_KEY)).toBe('tok')
    expect(window.location.hash).toBe('')
    expect(window.location.search).toBe('?x=1')
  })

  it.each([
    ['a refused code', () => new Response('{}', { status: 401 })],
    ['a malformed answer', () => new Response(JSON.stringify({ token: '' }))],
  ])('strips the fragment and stores nothing for %s', async (_name, answer) => {
    vi.mocked(fetch).mockResolvedValue(answer())
    window.history.replaceState(null, '', '/#login=' + CODE)

    expect(await consumeLoginFragment()).toBe(false)

    expect(localStorage.getItem(AUTH_TOKEN_KEY)).toBeNull()
    expect(window.location.hash).toBe('')
  })
})
