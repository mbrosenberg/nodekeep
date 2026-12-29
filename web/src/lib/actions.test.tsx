import { act, renderHook } from '@testing-library/react'
import { expect, it } from 'vitest'
import type { Run } from '../api/client'
import { useStartRun } from './actions'

const run = (id: string) => ({ id, title: `Restart ${id}`, status: 'running' }) as Run

it('does not show a run that was requested before the reset', async () => {
  const { result } = renderHook(() => useStartRun())
  let answer: (run: Run) => void = () => undefined
  let first: Promise<void> | undefined
  act(() => {
    first = result.current.start(() => new Promise((resolve) => (answer = resolve)))
  })
  expect(result.current.busy).toBe(true)
  act(() => result.current.reset())
  await act(() => result.current.start(() => Promise.resolve(run('2'))))
  await act(async () => {
    answer(run('1'))
    await first
  })
  expect(result.current.runId).toBe('2')
})
