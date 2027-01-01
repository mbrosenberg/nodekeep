import { timestampMs } from '@bufbuild/protobuf/wkt'
import { type AcceptedVulnerability, type Patch, PatchKind, type ScanTarget } from '../gen/nodekeep/v1/security_pb'
import { count, listOf, nearDay, sum } from '../ui/format'
import { stepFor } from './patches'
import { totalOf } from './severity-names'

/** Names a patch by what it brings, such as "Photos 2.4.1" or "openssl". */
export const nameOfPatch = ({ kind, title, to }: Patch) => (kind === PatchKind.VERSION ? `${title} ${to}` : title)

/** Names some things in a sentence. If there are more, it says how many others there are. */
export function someOf(names: string[], most = 3) {
  return names.length > most + 1 ? `${names.slice(0, most).join(', ')} and ${names.length - most} more` : listOf(names)
}

const closes = (closed: number, all: number) => (closed < all ? `${closed} of ${all}` : all === 1 ? 'it' : `all ${all}`)

/** Says what the patches of a place bring, in a line and what to know about it. */
export function patchTextOf(target: ScanTarget, patches: Patch[]): { text: string; note?: string; isThere?: boolean } {
  const step = stepFor(target, patches)
  const all = totalOf(target)
  if (step.kind === 'scan') return { text: 'Not scanned yet', note: target.problem ? 'The last scan has failed' : undefined }
  if (all === 0) return { text: 'Nothing to close' }
  if (step.kind === 'take over') return { text: 'Nobody patches it', note: 'Nodekeep patches what it manages' }
  const [only, ...others] = step.patches
  const closed = sum(step.patches.map(totalOf))
  if (!only || closed === 0) return { text: 'No patch yet', note: only ? `${nameOfPatch(only)} is only newer` : 'Nodekeep looks every day' }
  const isThere = true
  if (others.length > 0) return { text: `${count(step.patches.length, 'patch', 'patches')} close ${closes(closed, all)}`, note: someOf(step.patches.map(({ title }) => title)), isThere }
  const text = `${nameOfPatch(only)} closes ${closes(closed, all)}`
  if (only.doubt) return { text, note: 'It may be from somebody else', isThere }
  if (only.major) return { text, note: 'It has a new first number', isThere }
  return { text, note: closed < all && target.patchedRisk < target.risk ? `Its risk goes to ${target.patchedRisk}` : undefined, isThere }
}

/** Says how many vulnerabilities are accepted, and for how long. */
export function acceptedText(accepted: AcceptedVulnerability[]) {
  const ids = new Set(accepted.map(({ id }) => id)).size
  const [first] = accepted.flatMap(({ untilTime }) => untilTime ?? []).sort((a, b) => timestampMs(a) - timestampMs(b))
  const days = new Set(accepted.map(({ untilTime }) => untilTime && nearDay(untilTime)))
  const until = first && (days.size > 1 ? `, the first until ${nearDay(first)}` : ` until ${nearDay(first)}`)
  return { count: ids, text: `${ids === 1 ? 'is' : 'are'} accepted${until ?? ''}.` }
}
