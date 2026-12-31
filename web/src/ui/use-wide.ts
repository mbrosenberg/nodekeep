import { useSyncExternalStore } from 'react'

const wide = window.matchMedia('(min-width: 48rem)')

const watchWidth = (changed: () => void) => {
  wide.addEventListener('change', changed)
  return () => wide.removeEventListener('change', changed)
}

/** Whether there is more space than on a phone. */
export const isWide = () => wide.matches

export const useWide = () => useSyncExternalStore(watchWidth, isWide)
