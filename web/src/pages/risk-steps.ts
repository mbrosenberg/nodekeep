import type { ListVulnerabilitiesResponse, Patch, ScanTarget, Vulnerability } from '../gen/nodekeep/v1/security_pb'
import type { Segment } from '../ui/scale'
import { nameOfPatch } from './patch-texts'
import { harmless } from './patches'
import { lookOfRisk } from './risk-look'
import { totalOf } from './severity-names'

type Known = Pick<ListVulnerabilitiesResponse, 'targets' | 'vulnerabilities' | 'patches'>

/** What a patch takes from the risk, once those before it are there. */
export interface RiskStep {
  patch: Patch
  from: number
  to: number
}

/** What a patch has to take away to be worth its name on a scale from 0 to 100, and how many have one. */
const [worthy, mostNames] = [3, 5]

/** Calculates what each patch that needs no second thought takes away, if the one against the worst comes first. */
export function riskSteps({ targets, vulnerabilities, patches }: Known): RiskStep[] {
  const byId = new Map(patches.map((patch) => [patch.id, patch]))
  const applied = new Set<string>()
  const left = new Map<string, Vulnerability[]>(targets.map(({ id }) => [id, []]))
  for (const item of vulnerabilities) left.get(item.target)?.push(item)
  /** A newer image comes in place of the patches for the packages in the older one. */
  const patchOf = (target: ScanTarget, item: Vulnerability) => (target.update?.harmless ? target.update : byId.get(item.patchId))
  const worstIn = (target: ScanTarget) => {
    const open = (left.get(target.id) ?? []).filter((item) => !applied.has(patchOf(target, item)?.id ?? ''))
    return open.reduce<Vulnerability | undefined>((worst, item) => (worst && worst.risk >= item.risk ? worst : item), undefined)
  }
  const look = () =>
    targets
      .map((target) => {
        const { update } = target
        if (update && applied.has(update.id)) return { risk: update.remainingRisk, patch: undefined }
        const worst = worstIn(target)
        const patch = worst && patchOf(target, worst)
        return { risk: worst?.risk ?? 0, patch: patch?.harmless ? patch : undefined }
      })
      // Of two that are as bad, the one without a patch decides.
      .reduce((worst, other) => (other.risk > worst.risk || (other.risk === worst.risk && !other.patch) ? other : worst), { risk: 0, patch: undefined as Patch | undefined })
  const steps: RiskStep[] = []
  let now = look()
  while (now.patch) {
    applied.add(now.patch.id)
    const next = look()
    steps.push({ patch: now.patch, from: now.risk, to: next.risk })
    now = next
  }
  return steps
}

/** The parts of a risk on its scale: what stays, and then what each patch takes away, the last one first. */
export function riskSegments(known: Known, risk: number): Segment[] {
  // Some patches close what is less urgent than what stays.
  const steps = riskSteps(known).filter(({ from, to }) => to < from)
  const stays = steps.at(-1)?.to ?? risk
  const isSmall = ({ from, to }: RiskStep, index: number) => index >= mostNames || from - to < worthy
  let named = steps.findLastIndex((step, index) => !isSmall(step, index)) + 1
  // One alone has its own name.
  const all = harmless(known.patches).length
  if (named === steps.length - 1 && all === steps.length) named = steps.length
  const look = lookOfRisk(risk)
  const bg = look.bg === 'bg-ash' ? 'bg-bone-1' : look.bg
  const part = (title: string, size: number): Segment => ({ title, size, text: `−${size}`, bg, takes: true })
  const others = steps.slice(named)
  const first = others[0]
  return [
    { title: steps.length > 0 && stays > 0 ? 'No patch yet' : undefined, size: stays, text: steps.length > 0 ? `${stays} stays` : undefined, bg: steps.length > 0 ? 'bg-ash' : look.bg },
    ...(first ? [part(`${all - named} more`, first.from - stays)] : []),
    ...steps
      .slice(0, named)
      .map(({ patch, from, to }) => part(nameOfPatch(patch), from - to))
      .reverse(),
  ]
}

/** Says for somebody who cannot see the scale what the patches take away. */
export function riskSentence(segments: Segment[], risk: number) {
  const [stays, ...others] = segments
  if (others.length === 0) return risk > 0 ? `Risk ${risk}. No patch takes anything away.` : 'Risk 0.'
  return `Risk ${risk}. ${stays?.size ?? 0} stays. ${others.reverse().map(({ title, size }) => `${title}: ${size} less`).join('. ')}.`
}

/** The patches that somebody sees as such: those that close something. */
export const closing = (patches: Patch[]) => patches.filter((patch) => totalOf(patch) > 0)
