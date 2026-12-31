import { useSyncExternalStore } from 'react'
import type { At } from './file-path'

/** Files that somebody takes to another folder. */
export interface Moving {
  from: At
  /** What the user calls the folder. */
  title: string
  names: string[]
}

let moving: Moving | undefined
const listeners = new Set<() => void>()

/** Takes files along until the user opens the folder where they belong. */
export function setMoving(to: Moving | undefined) {
  moving = to
  listeners.forEach((listener) => listener())
}

const subscribe = (listener: () => void) => {
  listeners.add(listener)
  return () => void listeners.delete(listener)
}

export const useMoving = () => useSyncExternalStore(subscribe, () => moving)
