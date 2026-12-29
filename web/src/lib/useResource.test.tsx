import { act, render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { useResource } from './useResource'

function Probe() {
  const { data, error } = useResource('/api/v1/launcher')
  return <p>{error ?? (data ? 'loaded' : 'loading')}</p>
}

it('recovers from a failure, without counting the retry as use of the session', async () => {
  vi.useFakeTimers()
  const fetch = vi
    .fn<typeof window.fetch>(() => Promise.resolve(Response.json({ groups: [] })))
    .mockRejectedValueOnce(new TypeError('offline'))
  vi.stubGlobal('fetch', fetch)
  render(<Probe />)
  await act(() => vi.advanceTimersByTimeAsync(0))
  expect(screen.getByText('Nodekeep cannot be reached.')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(60_000))
  expect(screen.getByText('loaded')).toBeTruthy()
  expect(fetch.mock.calls.map(([, init]) => init?.headers)).toEqual([undefined, { 'Nodekeep-Background': '1' }])
  vi.useRealTimers()
})
