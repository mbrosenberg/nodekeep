import type { LinkProps } from '@tanstack/react-router'
import type { Change } from '../api'
import { caseOf } from '../changes'
import type { Run } from '../gen/nodekeep/v1/change_pb'
import type { GetOverviewResponse } from '../gen/nodekeep/v1/overview_pb'
import { type About, doingOf, isAbout } from '../runs'
import { count, listOf } from '../ui/format'
import type { IconName } from '../ui/icons'
import type { MarkKind, Warning } from '../ui/mark'
import type { Word } from '../ui/words'

/** A piece of a sentence. Names and numbers that matter stand out, and a color is that of a state. */
export type Piece = string | { text: string; look: 'strong' | 'mono' | 'red' | 'orange' | 'yellow' }
export type Sentence = readonly Piece[]

export const strong = (text: string): Piece => ({ text, look: 'strong' })
export const mono = (text: string): Piece => ({ text, look: 'mono' })

/** What somebody hears of a sentence. */
export const plain = (sentence: Sentence) => sentence.map((piece) => (typeof piece === 'string' ? piece : piece.text)).join('')

/** What ends a state: a change, another try of a run, or a page that helps. */
export type Action = { word: Word; subject: string } & ({ change: Change } | { retry: string } | { link: LinkProps })

/** How much of something is used, and what stays after the action. Both are from 0 to 1. */
export interface Level {
  label: string
  value: number
  after?: number
  color: 'ash' | 'yellow' | 'orange' | 'red'
}

/**
 * Something that is not as it should be, or could be better. Wrong does not work or is dangerous now,
 * look hurts if it stays, and better is only advice. What somebody has decided is no state.
 */
export interface State {
  level: 'wrong' | 'look' | 'better'
  sentence: Sentence
  /** Leaves out the sentence about the area, because this one says all that matters. */
  alone?: boolean
  action?: Action
  meter?: Level
  /** The tab that shows it, by its title. It is the first one unless it says another one. */
  tab?: string
  /** What it is about. While a run changes that, the state is no news. */
  about?: About
}

/** How an area is. */
export interface Look {
  /** In one sentence, such as "9 addresses, 1 of them open to the internet." */
  sentence: Sentence
  /** What to add while there is no state. */
  more?: Sentence
  /** The ones that matter most come first within their level. */
  states: State[]
}

export interface Tab {
  title: string
  link: LinkProps
}

export interface Entry {
  title: string
  icon: IconName
  link: LinkProps
  /** The parts of its page. Each of them has an address of its own, and the first one that of the entry. */
  tabs?: readonly Tab[]
  /** How the addresses begin that do not begin with that of the entry. */
  also?: readonly string[]
}

/** A part of the product: its place, what it says about itself, and which runs belong to it. */
export interface Area extends Entry {
  /** Returns nothing if nobody knows how it is. */
  look: (all: GetOverviewResponse) => Look | undefined
  /** Says whether a run with this change belongs to it. It only hears of those that take a while. */
  owns: (change: NonNullable<Change['case']>, run: Run, all: GetOverviewResponse) => boolean
  /** Says what such a run does, if its title does not say it well. */
  doing?: (run: Run, all: GetOverviewResponse) => Sentence | undefined
}

const order: State['level'][] = ['wrong', 'look', 'better']

/** The states of an area, with the worst one first. */
export const statesOf = (area: Area, all: GetOverviewResponse) => (area.look(all)?.states ?? []).toSorted((a, b) => order.indexOf(a.level) - order.indexOf(b.level))

/** The mark of an area in the menu, or of one of its tabs. What could only be better has none. */
export function markOf(area: Area, all: GetOverviewResponse, tab?: string): Warning | undefined {
  const [first] = area.tabs ?? []
  const worst = statesOf(area, all).find((state) => tab === undefined || (state.tab ?? first?.title) === tab)
  return worst?.level === 'better' ? undefined : worst?.level
}

/** What the overview says about an area. */
export interface AreaLine {
  mark: MarkKind
  sentence: Sentence
  action?: Action
  about?: About
  meter?: Level
}

/** Whether a run is about what a state says. */
const ends = (run: Run, { about, action }: State) => isAbout(run, about) || (action !== undefined && 'change' in action && action.change.case === caseOf(run.change))

const join = (...sentences: (Sentence | undefined)[]) =>
  sentences.filter((sentence) => sentence !== undefined && sentence.length > 0).flatMap((sentence, index) => (index > 0 ? [' ', ...(sentence ?? [])] : (sentence ?? [])))

/** The line of an area: what goes on there, or else its worst state, or else how it is. */
export function lineOf(area: Area, all: GetOverviewResponse, running: readonly Run[] = []): AreaLine {
  const look = area.look(all)
  if (!look) return { mark: 'none', sentence: ['Nodekeep cannot find out now how this is.'] }
  const run = running.find((run) => area.owns(caseOf(run.change), run, all))
  const [worst] = statesOf(area, all).filter((state) => !run || !ends(run, state))
  // Something else that is wrong does not wait for the end of a run.
  if (run && (!worst || worst.level === 'better')) return { mark: 'running', sentence: join(look.sentence, area.doing?.(run, all) ?? [strong(run.title), ' is running.']) }
  if (!worst) return { mark: 'good', sentence: join(look.sentence, look.more) }
  return { mark: worst.level, sentence: join(worst.alone ? undefined : look.sentence, worst.sentence), action: worst.action, about: worst.about, meter: worst.meter }
}

/** What a run does, in the middle of a sentence, such as "updating to 2.4.1". */
export const doingInText = (run: Run) => doingOf(run).replace(/^./, (letter) => letter.toLowerCase())

/** Some names, or how many there are if nobody wants to read all of them. */
export const namesOf = (names: readonly string[], singular: string, plural?: string) => (names.length > 2 ? count(names.length, singular, plural) : listOf([...names]))
