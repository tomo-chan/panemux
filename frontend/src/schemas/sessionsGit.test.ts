import { expect, it } from 'vitest'
import { SessionInfoSchema } from './index'

it('retains optional overview Git metadata and rejects malformed metadata', () => {
  const session = { id: 'pane', type: 'local', title: 'Pane', state: 'connected' }
  expect(SessionInfoSchema.parse({ ...session, git_info: { is_git: true, branch: 'topic' } }).git_info)
    .toEqual({ is_git: true, branch: 'topic' })
  expect(SessionInfoSchema.safeParse({ ...session, git_info: { is_git: 'yes' } }).success).toBe(false)
  expect(SessionInfoSchema.parse(session)).toEqual(session)
})
