import { type HardeningRule, HardeningState } from '../gen/nodekeep/v1/hardening_pb'
import { finds, searchText, wordsOf } from './security-filter'

/** Whether a rule waits for a fix or a decision. */
export const isOpen = (rule: HardeningRule) => rule.state === HardeningState.OPEN

/** The rules that somebody can look at, by their state. The first one is there without a choice. */
export const stateFilters = [
  { state: undefined, title: 'Open', matches: isOpen },
  { state: 'restart', title: 'After a restart', matches: (rule: HardeningRule) => rule.state === HardeningState.RESTART },
  { state: 'accepted', title: 'Accepted', matches: (rule: HardeningRule) => rule.state === HardeningState.ACCEPTED },
  { state: 'all', title: 'All', matches: () => true },
] as const

/** What the address says about the rules that the page shows. */
export interface HardeningFilter {
  state?: (typeof stateFilters)[number]['state']
  group?: string
  text?: string
}

/** Reads the filter from the address, where anything can stand. */
export const readHardeningFilter = ({ state, group, text }: Record<string, unknown>): HardeningFilter => ({
  state: stateFilters.find((filter) => filter.state === state)?.state,
  group: typeof group === 'string' && group !== '' ? group : undefined,
  text: searchText(text),
})

/** Returns the rules whose group and text fit, whatever their state. */
export function rulesIn(rules: HardeningRule[], { group, text }: HardeningFilter) {
  const fits = finds(text)
  return rules.filter((rule) => (!group || rule.group === group) && fits(wordsOf(rule.id, rule.title, rule.why, rule.reason, ...rule.problems, ...rule.effects, ...rule.lines)))
}

/** Whether Nodekeep can fix a rule that waits for it. */
export const canFix = (rule: HardeningRule) => isOpen(rule) && rule.canFix

/** The groups in their order, with how many of their rules hold. */
export const groupsOf = (all: HardeningRule[]) =>
  [...new Set(all.map((rule) => rule.group))].map((title) => {
    const rules = all.filter((rule) => rule.group === title)
    const numberOf = (state: HardeningState) => rules.filter((rule) => rule.state === state).length
    return { title, rules: rules.length, holding: numberOf(HardeningState.FULFILLED), open: numberOf(HardeningState.OPEN) }
  })
