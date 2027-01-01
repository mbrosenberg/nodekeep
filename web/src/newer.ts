import { createStore, useStore } from './store'

/** Why the page has to stay as it is for now. */
const reasons = new Set<string | symbol>()
const newer = createStore(false)

const reload = () => newer.get() && reasons.size === 0 && window.location.reload()

/** Says whether something would be lost if the page was loaded again. */
export function holdPage(reason: string | symbol, hold: boolean) {
  if (hold) reasons.add(reason)
  else if (reasons.delete(reason)) reload()
}

/** Keeps the page as it is until somebody calls the returned function. */
export function hold() {
  const reason = Symbol()
  holdPage(reason, true)
  return () => holdPage(reason, false)
}

/** Says that Nodekeep has a newer page than this one, which comes as soon as nothing holds it back. */
export function hearOfNewer() {
  if (newer.get()) return
  newer.set(true)
  reload()
}

/** Whether Nodekeep has a newer page than this one. */
export const useNewer = () => useStore(newer)
