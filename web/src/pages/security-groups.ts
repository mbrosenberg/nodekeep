import { type Patch, PatchKind, type Vulnerability } from '../gen/nodekeep/v1/security_pb'
import { type Numbers, severities } from './severity-names'

/** One vulnerability with all places that have it. */
export interface Cve {
  id: string
  /** Where it has the highest risk. */
  worst: Vulnerability
  targets: string[]
  packages: string[]
  patches: Patch[]
}

const collect = <T>(list: T[], value: T | undefined) => value !== undefined && !list.includes(value) && list.push(value)

/** Joins the entries of the same vulnerability. The first one has the highest risk. */
export function cvesOf(items: Vulnerability[], patches: Map<string, Patch>): Cve[] {
  const found = new Map<string, Cve>()
  for (const item of items) {
    const cve = found.get(item.id) ?? { id: item.id, worst: item, targets: [], packages: [], patches: [] }
    found.set(item.id, cve)
    collect(cve.targets, item.target)
    collect(cve.packages, item.package)
    collect(cve.patches, patches.get(item.patchId))
  }
  return [...found.values()]
}

/** A package of one place, with its vulnerabilities. */
export interface Package {
  name: string
  /** The one with the highest risk. */
  worst: Vulnerability
  items: Vulnerability[]
  numbers: Numbers
  /** Changes this package alone. */
  patch?: Patch
  /** Brings another image, which closes at least one of them. */
  update?: Patch
}

/** Joins the vulnerabilities of one place by package. The first package has the highest risk. */
export function packagesOf(items: Vulnerability[], patches: Map<string, Patch>): Package[] {
  const found = new Map<string, Package>()
  for (const item of items) {
    const entry = found.get(item.package) ?? { name: item.package, worst: item, items: [], numbers: { critical: 0, high: 0, medium: 0, low: 0 } }
    found.set(item.package, entry)
    entry.items.push(item)
    entry.numbers[severities.find(([, severity]) => severity === item.severity)?.[0] ?? 'low']++
    const patch = patches.get(item.patchId)
    if (patch?.kind === PatchKind.PACKAGE || patch?.kind === PatchKind.IMAGE_PACKAGE) entry.patch = patch
    else if (patch) entry.update = patch
  }
  return [...found.values()]
}
