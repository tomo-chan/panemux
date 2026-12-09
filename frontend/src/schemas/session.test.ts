import { describe, expect, it } from 'vitest'
import { AuthExchangeResponseSchema, SessionResponseSchema } from './index'

describe('SessionResponseSchema', () => {
  it('accepts a full response', () => {
    expect(SessionResponseSchema.safeParse({ command_center_enabled: true, agent_board_enabled: true }).success).toBe(true)
  })

  it.each([
    [{ command_center_enabled: true }],
    [{ agent_board_enabled: true }],
    [{ command_center_enabled: true, agent_board_enabled: 'true' }],
  ])('rejects %j', (value) => {
    expect(SessionResponseSchema.safeParse(value).success).toBe(false)
  })
})

describe('AuthExchangeResponseSchema', () => {
  it('accepts a token and rejects an empty or missing one', () => {
    expect(AuthExchangeResponseSchema.safeParse({ token: 'abc' }).success).toBe(true)
    expect(AuthExchangeResponseSchema.safeParse({ token: '' }).success).toBe(false)
    expect(AuthExchangeResponseSchema.safeParse({}).success).toBe(false)
  })
})
