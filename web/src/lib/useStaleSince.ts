import { useEffect, useState } from 'react'
import { useLive } from './live'

// The server observes the host every 10 seconds.
const STALE_MS = 35_000

/** Time of the last host observation if it is too old, or null. */
export function useStaleSince(): number | null {
  const receivedAt = useLive().host?.receivedAt
  const [expired, setExpired] = useState<number>()
  useEffect(() => {
    if (receivedAt === undefined) return
    // The observation may already be old when the component appears.
    const timer = window.setTimeout(() => setExpired(receivedAt), Math.max(0, receivedAt + STALE_MS - Date.now()))
    return () => window.clearTimeout(timer)
  }, [receivedAt])
  return receivedAt !== undefined && expired === receivedAt ? receivedAt : null
}
