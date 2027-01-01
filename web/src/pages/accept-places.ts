import type { Vulnerability } from '../gen/nodekeep/v1/security_pb'

/** A vulnerability with the places where somebody accepts it. */
export interface InPlaces {
  id: string
  title: string
  targets: string[]
}

/** Returns some vulnerabilities with those of their places that somebody means. Without any of these, one is left out. */
export function inPlaces(all: Vulnerability[], ids: string[], isMeant: (target: string) => boolean): InPlaces[] {
  const found = new Map<string, InPlaces>()
  for (const { id, title, target } of all) {
    if (!ids.includes(id) || !isMeant(target)) continue
    const entry = found.get(id) ?? { id, title, targets: [] }
    // It can be in several packages of one place.
    if (!entry.targets.includes(target)) entry.targets.push(target)
    found.set(id, entry)
  }
  return [...found.values()]
}
