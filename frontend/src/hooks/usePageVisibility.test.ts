import { act, renderHook } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { subscribePageVisibility, usePageVisibility } from './usePageVisibility'

it('shares one native listener and releases it after the final subscriber leaves', () => {
  Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' })
  const add = vi.spyOn(document, 'addEventListener')
  const remove = vi.spyOn(document, 'removeEventListener')
  const repaint = vi.fn()
  const terminal = subscribePageVisibility(repaint)
  const first = renderHook(usePageVisibility)
  const second = renderHook(usePageVisibility)
  expect(add.mock.calls.filter(([name]) => name === 'visibilitychange')).toHaveLength(1)
  act(() => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' })
    document.dispatchEvent(new Event('visibilitychange'))
  })
  expect(first.result.current).toBe(false)
  expect(second.result.current).toBe(false)
  expect(repaint).toHaveBeenCalledTimes(1)
  first.unmount()
  terminal()
  expect(remove.mock.calls.filter(([name]) => name === 'visibilitychange')).toHaveLength(0)
  second.unmount()
  expect(remove.mock.calls.filter(([name]) => name === 'visibilitychange')).toHaveLength(1)
  add.mockRestore()
  remove.mockRestore()
})
