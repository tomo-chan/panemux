// Shared with the dependency-free fixture lifecycle tests. Keep shutdown policy
// beside the server definitions so the tests exercise the policy Playwright uses.
export const AGENT_BOARD_BASE_URL = 'http://127.0.0.1:4174'
export const AGENT_BOARD_AGMSG_BASE_URL = 'http://127.0.0.1:4175'
export const COMMAND_CENTER_BASE_URL = 'http://127.0.0.1:4176'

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

const gracefulShutdown = { signal: 'SIGTERM' as const, timeout: 5000 }
export const ownedHomeServers = [
  { command: 'sh ./e2e/run-panemux-e2e.sh agent-board.yml 4174', url: AGENT_BOARD_BASE_URL, gracefulShutdown },
  { command: 'sh ./e2e/run-panemux-agent-board-e2e.sh', url: AGENT_BOARD_AGMSG_BASE_URL, gracefulShutdown },
  { command: 'sh ./e2e/run-panemux-command-center-e2e.sh', url: COMMAND_CENTER_BASE_URL, gracefulShutdown },
]
