import { act, render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { useResource } from './useResource'

function Probe({ version }: { version?: string }) {
  const { data, error } = useResource('/api/v1/launcher', undefined, version)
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

it('reloads in the background when the version changes, and keeps the old data until then', async () => {
  const fetch = vi.fn<typeof window.fetch>(() => Promise.resolve(Response.json({ groups: [] })))
  vi.stubGlobal('fetch', fetch)
  const { rerender } = render(<Probe version="1" />)
  await screen.findByText('loaded')
  rerender(<Probe version="1" />)
  rerender(<Probe version="2" />)
  expect(screen.getByText('loaded')).toBeTruthy()
  await act(() => Promise.resolve())
  expect(fetch.mock.calls.map(([, init]) => init?.headers)).toEqual([undefined, { 'Nodekeep-Background': '1' }])
})

it('shows an answer although the version changed meanwhile, and then loads again', async () => {
  const answers: ((response: Response) => void)[] = []
  vi.stubGlobal('fetch', vi.fn<typeof window.fetch>(() => new Promise((resolve) => answers.push(resolve))))
  const { rerender } = render(<Probe version="1" />)
  rerender(<Probe version="2" />)
  rerender(<Probe version="3" />)
  expect(answers).toHaveLength(1)
  answers[0]?.(Response.json({ groups: [] }))
  expect(await screen.findByText('loaded')).toBeTruthy()
  expect(answers).toHaveLength(2)
})
