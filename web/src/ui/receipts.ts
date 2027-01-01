import { createContext, useLayoutEffect } from 'react'
import type { Run } from '../gen/nodekeep/v1/change_pb'
import { holdPage } from '../newer'
import { type About, isAbout } from '../runs'
import { createStore, useStore } from '../store'
import { nearDay } from './format'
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

let last = 0
/** The places on the page, each with what its buttons are about. */
const places = new Map<string, About | undefined>()

interface Doings {
  all: readonly Doing[]
  /** The place that shows each of them now. */
  homes: ReadonlyMap<number, string | undefined>
  /** Those without a place. */
  lost: readonly Doing[]
}

const doings = createStore<Doings>({ all: [], homes: new Map(), lost: [] })

/** A receipt whose button is gone is shown at what its run was about, if that is on the page. */
function homeOf({ slot, done }: Doing) {
  if (slot !== undefined && places.has(slot)) return slot
  for (const [place, about] of places) if (done && isAbout(done, about)) return place
  return undefined
}

function publish(change: (all: readonly Doing[]) => readonly Doing[] = (all) => all) {
  const before = doings.get()
  const all = change(before.all)
  const homes = new Map(all.map((doing) => [doing.key, homeOf(doing)]))
  const lost = all.filter(({ key }) => homes.get(key) === undefined)
  const isSame = lost.length === before.lost.length && lost.every((doing, index) => doing === before.lost[index])
  doings.set({ all, homes, lost: isSame ? before.lost : lost })
  // Somebody still has to read it, or wants it back.
  holdPage('receipt', all.length > 0)
}

/** Says that an action has begun at a place. What was there before makes room. Returns its key. */
export function begin(word: Word, slot?: string) {
  const key = ++last
  publish((all) => [...all.filter((doing) => slot === undefined || doing.slot !== slot), { key, slot, word }])
  return key
}

export const waits = (key: number, waitsFor?: string) => publish((all) => all.map((doing) => (doing.key === key ? { ...doing, waitsFor } : doing)))

export const end = (key: number) => publish((all) => all.filter((doing) => doing.key !== key))

/** Leaves a receipt for a run that has ended well. */
export function leaveReceipt(key: number, done: Run, away = false) {
  publish((all) => all.map((doing) => (doing.key === key ? { ...doing, waitsFor: undefined, done, away } : doing)))
  setTimeout(() => end(key), receiptLifetime)
}

/** What goes on at a place. */
export const useDoing = (slot: string) => useStore(doings, ({ all, homes }) => all.findLast(({ key }) => homes.get(key) === slot))

/** What has no place any more, for example because its row is gone. */
export const useLostDoings = () => useStore(doings, ({ lost }) => lost)

/** The last thing that somebody has done here, for a phone, which has one line for it. */
export const useLastReceipt = () => useStore(doings, ({ all }) => all.findLast(({ done }) => done))

/** Keeps a place for as long as the component is there. */
export function usePlace(slot: string, about?: About) {
  const { kind, name } = about ?? {}
  useLayoutEffect(() => {
    places.set(slot, kind !== undefined && name !== undefined ? { kind, name } : undefined)
    if (doings.get().all.length > 0) publish()
    return () => {
      places.delete(slot)
      if (doings.get().all.length > 0) publish()
    }
  }, [slot, kind, name])
}

/** The place around a button. */
export const SlotContext = createContext<string | undefined>(undefined)

/** What a receipt says, and for how long the way back is there if that has an end. */
export const receiptText = ({ word, done, away }: Doing) => `${away && done ? `${done.title}: done.` : `${doneOf(word)}.`}${done?.keptUntil ? ` Kept until ${nearDay(done.keptUntil)}.` : ''}`
