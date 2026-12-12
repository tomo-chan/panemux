// Every e2e fixture config sets server.auth_token to this value, and the
// Playwright configs store it in each origin's localStorage the way a login
// URL would (see frontend/src/utils/auth.ts).
export const E2E_AUTH_TOKEN = 'panemux-e2e-token'
export const E2E_AUTH_HEADERS = { Authorization: `Bearer ${E2E_AUTH_TOKEN}` }

export function signedInStorageState(baseURLs: string[]) {
  return {
    cookies: [],
    origins: baseURLs.map(origin => ({
      origin,
      localStorage: [{ name: 'panemux.token', value: E2E_AUTH_TOKEN }],
    })),
  }
}
