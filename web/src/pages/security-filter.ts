import { type ScanTarget, type Severity, TargetKind } from '../gen/nodekeep/v1/security_pb'
import type { ListWorkloadsResponse } from '../gen/nodekeep/v1/workload_pb'
import { severities } from './severity-names'

/** What the address of a page about security says about the rows that it shows. */
export interface SecurityFilter {
  /** The node, a group, or one workload or container, such as "app/photos". */
  where?: string
  severity?: Severity
  only?: Trait
  text?: string
}

/** What a list says if nothing in it fits the filter. */
export const nothing = 'Nothing fits what you have chosen.'

/** What somebody can look for besides the place and the severity. */
export const traits = {
  patch: 'With a patch',
  'no-patch': 'No patch yet',
  attacked: 'Attacks are known',
  internet: 'Reachable from the internet',
  newer: 'Only newer',
  accepted: 'Accepted',
} as const
export type Trait = keyof typeof traits

/** Reads a text that says something. */
export const presentText = (value: unknown) => (typeof value === 'string' && value !== '' ? value : undefined)

/** Reads what somebody looks for. An address can have a number there. */
export const searchText = (value: unknown) => presentText(typeof value === 'number' ? String(value) : value)

/** Reads the filter from the address, where anything can stand. */
export const readFilter = ({ where, severity, only, ...search }: Record<string, unknown>): SecurityFilter => ({
  where: presentText(where),
  severity: severities.find(([, known]) => known === severity)?.[1],
  only: typeof only === 'string' && Object.hasOwn(traits, only) ? (only as Trait) : undefined,
  text: searchText(search.text),
})

const groups: Partial<Record<string, TargetKind>> = { node: TargetKind.NODE, apps: TargetKind.APP, platform: TargetKind.PLATFORM, others: TargetKind.CONTAINER }

const nameIn = (where: string) => where.slice(where.indexOf('/') + 1)

/** Whether something is in a place that somebody has chosen. */
export function isIn(where: string | undefined, target: ScanTarget) {
  if (!where) return true
  if (Object.hasOwn(groups, where)) return target.kind === groups[where]
  return (where.startsWith('container/') ? target.containers : target.workloads).includes(nameIn(where))
}

/** The places that somebody can choose, in groups. */
export function placesOf(node: string, workloads?: ListWorkloadsResponse, chosen = ''): [string, [string, string][]][] {
  const { apps, platform, unmanaged } = workloads ?? { apps: [], platform: [], unmanaged: [] }
  const containers = [...apps, ...platform].flatMap((workload) => workload.containers).concat(unmanaged)
  const groups: [string, [string, string][]][] = [
    ['', [['node', node]]],
    ['Apps', [['apps', 'All apps'], ...apps.map(({ name, title }): [string, string] => [`app/${name}`, title])]],
    ['Platform', [['platform', 'All services'], ...platform.map(({ name, title }): [string, string] => [`app/${name}`, title])]],
    ['Containers', [...(unmanaged.length > 0 ? [['others', 'All that nobody manages'] as [string, string]] : []), ...containers.map(({ name }): [string, string] => [`container/${name}`, name])]],
  ]
  // Such as an app that is gone.
  if (chosen && !groups.some(([, places]) => places.some(([place]) => place === chosen))) groups[0]?.[1].push([chosen, nameIn(chosen)])
  return groups
}

/** What the filter compares of one row. */
export interface Facts {
  targets: ScanTarget[]
  severities: Severity[]
  words: string
}

/** Tells whether the place and the text of a row fit. */
export function fitsIn({ where, text }: SecurityFilter) {
  const hasText = finds(text)
  return ({ targets, words }: Facts) => (!where || targets.some((target) => isIn(where, target))) && hasText(words)
}

/** Tells whether words have all that somebody looks for. */
export function finds(text = '') {
  const terms = text.toLowerCase().split(/\s+/)
  return (words: string) => terms.every((term) => words.includes(term))
}

/** Joins what the text of the filter can find. */
export const wordsOf = (...words: (string | undefined)[]) => words.join(' ').toLowerCase()
