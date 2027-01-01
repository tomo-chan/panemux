import { describe, expect, it } from 'vitest'
import { AuthExchangeResponseSchema, SessionResponseSchema } from './index'

describe('SessionResponseSchema', () => {
  it('accepts a full response', () => {
    expect(SessionResponseSchema.safeParse({ relay_enabled: true }).success).toBe(true)
  })

  it.each([
    [{}],
    [{ relay_enabled: 'true' }],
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
