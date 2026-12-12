import { expect, test } from '@playwright/test'
import { E2E_AUTH_HEADERS } from './fixture-servers'

// This browser starts with no token: the signed-in state the other specs
// share is what this one establishes for itself.
test.use({ storageState: { cookies: [], origins: [] } })

test('a browser without the token is told how to sign in, and a login URL signs it in once', async ({ page, request }) => {
  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'Sign in to panemux' })).toBeVisible()
  await expect(page.locator('[data-pane-id]')).toHaveCount(0)
  // Nothing the app would have asked for is served without the token.
  expect((await request.get('/api/layout')).status()).toBe(401)

  const issued = await request.post('/api/auth/codes', { headers: E2E_AUTH_HEADERS })
  expect(issued.status()).toBe(200)
  const { code } = (await issued.json()) as { code: string }

  await page.goto(`/#login=${code}`)
  await expect(page.locator('[data-pane-id]').first()).toBeVisible()
  // The code leaves the address bar as soon as it is traded.
  expect(new URL(page.url()).hash).toBe('')
  expect(await page.evaluate(() => localStorage.getItem('panemux.token'))).not.toBeNull()

  // A used code does not sign a second browser in.
  const other = await page.context().browser()!.newContext()
  const second = await other.newPage()
  await second.goto(new URL(`/#login=${code}`, page.url()).toString())
  await expect(second.getByRole('heading', { name: 'Sign in to panemux' })).toBeVisible()
  await other.close()
})
