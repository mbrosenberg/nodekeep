import { type HardeningRule, HardeningState } from '../gen/nodekeep/v1/hardening_pb'
import { finds, searchText, wordsOf } from './security-filter'

/** The rule that containers cannot harm the node. Its problems begin with the names of those that can. */
export const containerRule = 'docker-power'

/** Whether a rule waits for a fix or a decision. */
export const isOpen = (rule: HardeningRule) => rule.state === HardeningState.OPEN

const has = (state: HardeningState) => (rule: HardeningRule) => rule.state === state

/** The rules that somebody can look at, by their state. Without a choice, those are there that are open. */
export const stateFilters = [
  { state: 'all', title: 'All', matches: () => true },
  { state: undefined, title: 'Open', matches: isOpen },
  { state: 'restart', title: 'After a restart', matches: has(HardeningState.RESTART) },
  { state: 'accepted', title: 'Accepted', matches: has(HardeningState.ACCEPTED) },
  { state: 'holds', title: 'Holds', matches: has(HardeningState.FULFILLED) },
  { state: 'impossible', title: 'Not possible here', matches: has(HardeningState.IMPOSSIBLE) },
] as const

/** What the address says about the rules that the page shows. */
export interface HardeningFilter {
  state?: (typeof stateFilters)[number]['state']
  text?: string
  /** The groups that somebody has unfolded. */
  unfolded?: string[]
  /** The groups that somebody has folded in a list that begins unfolded. */
  closed?: string[]
}

const namesIn = (value: unknown) => {
  const names = Array.isArray(value) ? value.filter((name) => typeof name === 'string') : []
  return names.length > 0 ? names : undefined
}

/** Reads the filter from the address, where anything can stand. */
export const readHardeningFilter = ({ state, text, unfolded, closed }: Record<string, unknown>): HardeningFilter => ({
  state: stateFilters.find((filter) => filter.state === state)?.state,
  text: searchText(text),
  unfolded: namesIn(unfolded),
  closed: namesIn(closed),
})

/** Whether somebody looks for some rules. Their groups begin unfolded, and the others are not there. */
export const isSearch = ({ text }: HardeningFilter) => Boolean(text)

/** Whether the rules are in their groups. A list of one state is so short that each rule names its group. */
export const isGrouped = ({ state }: HardeningFilter) => state === 'all'

export const isUnfolded = (filter: HardeningFilter, group: string) => (isSearch(filter) ? !filter.closed?.includes(group) : (filter.unfolded?.includes(group) ?? false))

const toggled = (names: string[] = [], name: string) => namesIn(names.includes(name) ? names.filter((other) => other !== name) : [...names, name])

/** What changes in the filter if somebody folds or unfolds a group. */
export const foldGroup = (filter: HardeningFilter, group: string): HardeningFilter =>
  isSearch(filter) ? { closed: toggled(filter.closed, group) } : { unfolded: toggled(filter.unfolded, group) }

/** Returns the rules whose text fits, whatever their state. */
export function rulesIn(rules: HardeningRule[], { text }: HardeningFilter) {
  const fits = finds(text)
  return rules.filter((rule) => fits(wordsOf(rule.id, rule.title, rule.why, rule.reason, ...rule.problems, ...rule.effects, ...rule.lines)))
}

/** Whether Nodekeep can fix a rule that waits for it. */
export const canFix = (rule: HardeningRule) => isOpen(rule) && rule.canFix

/** The groups in their order, with their rules. */
export const groupsOf = (all: HardeningRule[]) => [...new Set(all.map((rule) => rule.group))].map((title) => ({ title, rules: all.filter((rule) => rule.group === title) }))

/** How many rules hold, of those that can hold on this node. */
export function holding(rules: HardeningRule[]) {
  const possible = rules.filter((rule) => rule.state !== HardeningState.IMPOSSIBLE)
  return { hold: possible.filter(has(HardeningState.FULFILLED)).length, of: possible.length }
}

/** What a fix of several rules does besides its changes, each once, with the groups of its rules. */
export function effectsOf(rules: HardeningRule[]) {
  const effects = new Map<string, Set<string>>()
  for (const { group, effects: found } of rules) {
    for (const effect of found) effects.set(effect, (effects.get(effect) ?? new Set()).add(group))
  }
  return [...effects].map(([effect, groups]) => ({ effect, groups: [...groups] }))
}

/** Returns what one line of a file is now and with the fix, or nothing if the fix changes more than that. */
export function changeOf(all: string[]) {
  // A comment changes nothing.
  const lines = all.filter((line) => !/^[-+]\s*#/.test(line))
  const [now, then, places] = ['-', '+', ''].map((sign) => lines.filter((line) => (sign === '' ? !/^[-+]/.test(line) : line.startsWith(sign))))
  if (!now || !then || !places || now.length > 1 || then.length > 1 || places.length > 1) return
  const [before, after] = [now[0]?.slice(1).trim(), then[0]?.slice(1).trim()]
  return before || after ? { place: places[0], before, after } : undefined
}
