import { expect, test, vi } from 'vitest'
import { hearOfNewer, hold, holdPage } from './newer'

test('a newer page waits until nothing would be lost', () => {
  const reload = vi.fn()
  vi.stubGlobal('window', { location: { reload } })
  holdPage('uploads', true)
  holdPage('form', true)
  // Two changes go on, or wait for another one.
  const [first, second] = [hold(), hold()]
  hearOfNewer()
  holdPage('uploads', false)
  holdPage('run', false)
  expect(reload).not.toHaveBeenCalled()
  holdPage('form', false)
  first()
  first()
  expect(reload).not.toHaveBeenCalled()
  second()
  expect(reload).toHaveBeenCalledOnce()
})
