import { useSyncExternalStore } from 'react'

/** Why the page has to stay as it is for now. */
const reasons = new Set<string>()
const listeners = new Set<() => void>()
let newer = false

const reload = () => newer && reasons.size === 0 && window.location.reload()

/** Says whether something would be lost if the page was loaded again. */
export function holdPage(reason: string, hold: boolean) {
  if (hold) reasons.add(reason)
  else if (reasons.delete(reason)) reload()
}

/** Says that Nodekeep has a newer page than this one, which comes as soon as nothing holds it back. */
export function hearOfNewer() {
  if (newer) return
  newer = true
  for (const listener of listeners) listener()
  reload()
}

const listen = (listener: () => void) => {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

/** Whether Nodekeep has a newer page than this one. */
export const useNewer = () => useSyncExternalStore(listen, () => newer)
