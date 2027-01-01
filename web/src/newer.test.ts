import { expect, test, vi } from 'vitest'
import { hearOfNewer, holdPage } from './newer'

test('a newer page waits until nothing would be lost', () => {
  const reload = vi.fn()
  vi.stubGlobal('window', { location: { reload } })
  holdPage('uploads', true)
  holdPage('form', true)
  hearOfNewer()
  holdPage('uploads', false)
  holdPage('run', false)
  expect(reload).not.toHaveBeenCalled()
  holdPage('form', false)
  expect(reload).toHaveBeenCalledOnce()
})
