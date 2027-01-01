import { createStore, useStore } from '../store'
import type { At } from './file-path'

/** Files that somebody takes to another folder. */
export interface Moving {
  from: At
  /** What the user calls the folder. */
  title: string
  names: string[]
}

const moving = createStore<Moving | undefined>(undefined)

/** Takes files along until the user opens the folder where they belong. */
export const setMoving = moving.set

export const useMoving = () => useStore(moving)
