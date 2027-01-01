import { createContext, useLayoutEffect, useSyncExternalStore } from 'react'
import type { Run } from '../gen/nodekeep/v1/change_pb'
import { type About, isAbout } from '../runs'
import { doneOf, type Word } from './words'

/** What a click has begun, and what it leaves for a moment once it is done. */
export interface Doing {
  key: number
  /** The place of the button. That one shows it, for as long as it is on the page. */
  slot?: string
  word: Word
  /** The title of the run that it waits for. */
  waitsFor?: string
  /** The run, once it has ended well. Until then, the action goes on. */
  done?: Run
  /** Whether somebody has gone to another page since then, where its word alone says nothing. */
  away?: boolean
}

/** How long a receipt stays. */
const receiptLifetime = 8000

let doings: readonly Doing[] = []
let last = 0
/** The places on the page, each with what its buttons are about. */
const places = new Map<string, About | undefined>()
/** The place that shows each of them now. */
let homes = new Map<number, string | undefined>()
/** What is on the page, for those who show what has lost its place. */
let orphans: readonly Doing[] = []
const listeners = new Set<() => void>()

/** A receipt whose button is gone is shown at what its run was about, if that is on the page. */
function homeOf({ slot, done }: Doing) {
  if (slot !== undefined && places.has(slot)) return slot
  for (const [place, about] of places) if (done && isAbout(done, about)) return place
  return undefined
}

function publish(next: readonly Doing[]) {
  doings = next
  homes = new Map(doings.map((doing) => [doing.key, homeOf(doing)]))
  const lost = doings.filter(({ key }) => homes.get(key) === undefined)
  if (lost.length !== orphans.length || lost.some((doing, index) => doing !== orphans[index])) orphans = lost
  for (const listener of listeners) listener()
}

const listen = (listener: () => void) => {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

/** Says that an action has begun at a place. What was there before makes room. Returns its key. */
export function begin(word: Word, slot?: string) {
  const key = ++last
  publish([...doings.filter((doing) => slot === undefined || doing.slot !== slot), { key, slot, word }])
  return key
}

export const waits = (key: number, waitsFor?: string) => publish(doings.map((doing) => (doing.key === key ? { ...doing, waitsFor } : doing)))

export const end = (key: number) => publish(doings.filter((doing) => doing.key !== key))

/** Leaves a receipt for a run that has ended well. */
export function leaveReceipt(key: number, done: Run, away = false) {
  publish(doings.map((doing) => (doing.key === key ? { ...doing, waitsFor: undefined, done, away } : doing)))
  setTimeout(() => end(key), receiptLifetime)
}

/** What goes on at a place. */
export const useDoing = (slot: string) => useSyncExternalStore(listen, () => doings.findLast(({ key }) => homes.get(key) === slot))

/** What has no place any more, for example because its row is gone. */
export const useLostDoings = () => useSyncExternalStore(listen, () => orphans)

/** The last thing that somebody has done here, for a phone, which has one line for it. */
export const useLastReceipt = () => useSyncExternalStore(listen, () => doings.findLast(({ done }) => done))

/** Keeps a place for as long as the component is there. */
export function usePlace(slot: string, about?: About) {
  const { kind, name } = about ?? {}
  useLayoutEffect(() => {
    places.set(slot, kind !== undefined && name !== undefined ? { kind, name } : undefined)
    if (doings.length > 0) publish(doings)
    return () => {
      places.delete(slot)
      if (doings.length > 0) publish(doings)
    }
  }, [slot, kind, name])
}

/** The place around a button. */
export const SlotContext = createContext<string | undefined>(undefined)

export const receiptText = ({ word, done, away }: Doing) => (away && done ? `${done.title}: done.` : `${doneOf(word)}.`)
