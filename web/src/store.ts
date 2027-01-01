import { useSyncExternalStore } from 'react'

/** A value that lives outside of the components, and tells them when it is another one. */
export interface Store<T> {
  get: () => T
  set: (value: T) => void
  listen: (listener: () => void) => () => void
}

export function createStore<T>(value: T): Store<T> {
  const listeners = new Set<() => void>()
  return {
    get: () => value,
    set: (next) => {
      if (next === value) return
      value = next
      // A listener can go away while the others still hear of it.
      for (const listener of [...listeners]) listener()
    },
    listen: (listener) => {
      listeners.add(listener)
      return () => void listeners.delete(listener)
    },
  }
}

/** A part of a store. The component only renders again if that part is another one. */
export const useStore = <T, Part = T>(store: Store<T>, select: (value: T) => Part = (value) => value as unknown as Part) => useSyncExternalStore(store.listen, () => select(store.get()))
