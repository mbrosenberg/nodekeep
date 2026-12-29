import { act, render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import type { HostStatus } from '../api/client'
import { LiveContext } from './live'
import { useStaleSince } from './useStaleSince'

function Probe() {
  return <p>{useStaleSince() === null ? 'fresh' : 'stale'}</p>
}

it('counts from the observation, not from when the page was opened', () => {
  vi.useFakeTimers()
  const host = { value: {} as HostStatus, receivedAt: Date.now() - 3_600_000 }
  render(
    <LiveContext value={{ connection: 'live', apps: {}, host }}>
      <Probe />
    </LiveContext>,
  )
  act(() => void vi.advanceTimersByTime(0))
  expect(screen.getByText('stale')).toBeTruthy()
  vi.useRealTimers()
})
