import { AuthExchangeResponseSchema } from '../schemas'

// Every /api and /ws request carries the instance token. The browser gets
// it once, from a one-time login code in the URL fragment that
// `panemux --open` or `panemux login-url` produces, and keeps it in this
// origin's localStorage. A cookie is not used: cookies are shared across
// ports, so one would reach any other server on the same host.
// See docs/security/auth.md.
export const AUTH_TOKEN_KEY = 'panemux.token'

const LOGIN_FRAGMENT = /^#login=([0-9a-f]{32})$/

export function authToken(): string {
  try {
    return localStorage.getItem(AUTH_TOKEN_KEY) ?? ''
  } catch {
    return ''
  }
}

// apiFetch is fetch with the token. With no token stored the call is passed
// through unchanged; the server then answers 401.
export function apiFetch(...args: [input: string, init?: RequestInit]): Promise<Response> {
  const token = authToken()
  if (!token) return fetch(...args)
  const [input, init] = args
  const headers = new Headers(init?.headers)
  headers.set('Authorization', `Bearer ${token}`)
  return fetch(input, { ...init, headers })
}

// wsProtocols offers the token as the WebSocket subprotocol: a browser
// cannot set Authorization on an upgrade.
export function wsProtocols(): string[] {
  const token = authToken()
  return token ? [token] : []
}

// consumeLoginFragment trades a #login=<code> fragment for the token, stores
// it, and removes the fragment from the address bar and history whether or
// not the exchange worked. It reports whether a token was stored.
export async function consumeLoginFragment(): Promise<boolean> {
  const match = LOGIN_FRAGMENT.exec(window.location.hash)
  if (!match) return false
  window.history.replaceState(null, '', window.location.pathname + window.location.search)
  try {
    const res = await fetch('/api/auth/exchange', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code: match[1] }),
    })
    if (!res.ok) return false
    const { token } = AuthExchangeResponseSchema.parse(await res.json())
    localStorage.setItem(AUTH_TOKEN_KEY, token)
    return true
  } catch {
    return false
  }
}
