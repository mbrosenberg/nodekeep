import { type ListVulnerabilitiesResponse, type Patch, PatchKind, Reach, type ScanTarget, TargetKind, type Vulnerability } from '../gen/nodekeep/v1/security_pb'

const isImage = ({ kind }: Patch) => kind === PatchKind.VERSION || kind === PatchKind.REBUILD

/** What a run does for some patches: a newer image comes in place of the patches for the packages in the older one. */
export function together(patches: Patch[]) {
  const replaced = new Set(patches.filter(isImage).map(({ target }) => target))
  return patches.filter((patch) => isImage(patch) || !replaced.has(patch.target))
}

/** The patches that somebody can apply at once without a second thought. */
export const harmless = (patches: Patch[]) => together(patches.filter((patch) => patch.harmless))

/** What Update installs: a new first number only if there is nothing else, and nothing that may be from somebody else. */
export function newest(updates: Patch[]) {
  const small = updates.filter((patch) => !patch.major)
  return (small.length > 0 ? small : updates).filter((patch) => !patch.doubt)
}

/** What a button applies: all that need no second thought, or else the first one. */
export function offered(patches: Patch[]) {
  const all = harmless(patches)
  return all.length > 0 ? all : patches.slice(0, 1)
}

/** What to do about a place, and with which patches. */
export function stepFor(target: ScanTarget, patches: Patch[]): { kind: 'scan' | 'take over' | 'patch' | 'nothing'; patches: Patch[] } {
  if (!target.scanTime) return { kind: 'scan', patches: [] }
  // Nodekeep patches only what it manages.
  if (target.kind === TargetKind.CONTAINER) return { kind: 'take over', patches: [] }
  const all = offered(patches)
  return { kind: all.length > 0 ? 'patch' : 'nothing', patches: all }
}

/** Says what a patch installs, such as "2.4.1 to 2.5.0". */
export const versionsOf = ({ kind, from, to }: Patch) => (kind === PatchKind.REBUILD ? `${from}, built again` : `${from} to ${to}`)

/** Says which version is there, such as "2.5.0 is there". */
export const newVersionOf = ({ kind, to }: Patch) => (kind === PatchKind.REBUILD ? `${to} was built again` : `${to} is there`)

/** The targets of a scan that some containers belong to. */
export const targetsOf = (targets: ScanTarget[], containers: string[]) => targets.filter((target) => target.containers.some((container) => containers.includes(container)))

/** From where somebody can reach a target. */
export const reaches: Record<Reach, { title: string; text: string }> = {
  [Reach.UNSPECIFIED]: { title: 'Nobody', text: 'nobody can reach it' },
  [Reach.CONTAINERS]: { title: 'Other containers', text: 'only other containers can reach it' },
  [Reach.HOME]: { title: 'Home', text: 'it is reachable from home' },
  [Reach.INTERNET]: { title: 'Internet', text: 'it is reachable from the internet' },
}

/** Says how likely an attack within 30 days is, or nothing if nobody knows. */
export function likelihood({ likelihood }: { likelihood: number }) {
  if (likelihood === 0) return ''
  const percent = likelihood * 100
  return percent < 1 ? '< 1 %' : `${Math.round(percent)} %`
}

const attackOf = (item: Vulnerability) => (item.exploited ? 'Attacks are known' : likelihood(item) ? `An attack within 30 days has a likelihood of ${likelihood(item)}` : 'Nothing is known about attacks')

/** Says why a vulnerability is as urgent as it is. */
export const reasonOf = (item: Vulnerability, target: ScanTarget) => `${item.title.replace(/\.$/, '')}. ${attackOf(item)}, and ${reaches[target.reach].text}.`

/** Finds what belongs together in the answer of the agent. */
export function indexOf(data: ListVulnerabilitiesResponse) {
  return { targets: new Map(data.targets.map((target) => [target.id, target])), patches: new Map(data.patches.map((patch) => [patch.id, patch])) }
}
