import { type ScanTarget, type Severity, TargetKind } from '../gen/nodekeep/v1/security_pb'
import type { ListWorkloadsResponse } from '../gen/nodekeep/v1/workload_pb'

/** What the address of a page about security says about the rows that it shows. */
export interface SecurityFilter {
  /** The node, a group, or one workload or container, such as "app/photos". */
  where?: string
  severity?: Severity
  only?: Trait
  text?: string
}

/** What somebody can look for besides the place and the severity. */
export const traits = {
  patch: 'With a patch',
  'no-patch': 'No patch yet',
  attacked: 'Attacks are known',
  internet: 'Reachable from the internet',
  newer: 'Only newer',
} as const
export type Trait = keyof typeof traits

const text = (value: unknown) => (typeof value === 'string' && value !== '' ? value : undefined)

/** Reads the filter from the address, where anything can stand. */
export const readFilter = ({ where, severity, only, ...search }: Record<string, unknown>): SecurityFilter => ({
  where: text(where),
  severity: severity === 1 || severity === 2 || severity === 3 || severity === 4 ? severity : undefined,
  only: typeof only === 'string' && Object.hasOwn(traits, only) ? (only as Trait) : undefined,
  // An address can have a number there.
  text: text(typeof search.text === 'number' ? String(search.text) : search.text),
})

const groups: Partial<Record<string, TargetKind>> = { node: TargetKind.NODE, apps: TargetKind.APP, platform: TargetKind.PLATFORM, others: TargetKind.CONTAINER }

/** Whether something is in a place that somebody has chosen. */
export function isIn(where: string | undefined, target: ScanTarget) {
  if (!where) return true
  if (Object.hasOwn(groups, where)) return target.kind === groups[where]
  const name = where.slice(where.indexOf('/') + 1)
  return (where.startsWith('container/') ? target.containers : target.workloads).includes(name)
}

/** The places that somebody can choose, in groups. */
export function placesOf({ apps, platform, unmanaged }: ListWorkloadsResponse): [string, [string, string][]][] {
  const containers = [...apps, ...platform].flatMap((workload) => workload.containers).concat(unmanaged)
  return [
    ['Apps', [['apps', 'All apps'], ...apps.map(({ name, title }): [string, string] => [`app/${name}`, title])]],
    ['Platform', [['platform', 'All services'], ...platform.map(({ name, title }): [string, string] => [`app/${name}`, title])]],
    ['Containers', [...(unmanaged.length > 0 ? [['others', 'All that nobody manages'] as [string, string]] : []), ...containers.map(({ name }): [string, string] => [`container/${name}`, name])]],
  ]
}

/** What the filter compares of one row. */
export interface Facts {
  targets: ScanTarget[]
  severities: Severity[]
  traits: Partial<Record<Trait, boolean>>
  words: (string | undefined)[]
}

/** Whether a row fits, apart from its severity. */
export function fits({ where, only, text = '' }: SecurityFilter, facts: Facts) {
  if (where && !facts.targets.some((target) => isIn(where, target))) return false
  if (only && !facts.traits[only]) return false
  const about = facts.words.join(' ').toLowerCase()
  return text
    .toLowerCase()
    .split(/\s+/)
    .every((term) => about.includes(term))
}
