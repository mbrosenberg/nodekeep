import { useEffect, useState } from 'react'

/** The time, which goes on each second unless it has stopped. */
export function useNow(stopped = false) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (stopped) return
    const timer = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [stopped])
  return now
}
