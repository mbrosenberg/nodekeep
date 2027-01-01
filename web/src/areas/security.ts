import type { SecurityOverview } from '../gen/nodekeep/v1/overview_pb'
import { bandOf } from '../pages/risk-look'
import { count } from '../ui/format'
import type { Ink } from '../ui/ledger'
import { type Action, type Area, mono, type Sentence, type State, strong } from './area'

/** The harmless patches, all at once. */
const applyAll = (ids: string[]): Action => ({ word: ids.length > 1 ? 'Apply all patches' : 'Apply patch', subject: 'for the node and the apps', change: { case: 'applyPatches', value: { patchIds: ids } } })

/** What can be done about the risk, and the words for it. */
function remedy({ totals, harmlessPatches, worstNeedsLook }: SecurityOverview): { text: Sentence; action: Action; after?: number } {
  const { risk = 0, patchedRisk = 0 } = totals ?? {}
  if (patchedRisk < risk) return { text: [', and ', strong(String(patchedRisk)), ' with all patches.'], action: applyAll(harmlessPatches), after: patchedRisk / 100 }
  if (worstNeedsLook) return { text: ['. Have a look at the patch for it first.'], action: { word: 'Show', subject: 'the patches', link: { to: '/security/patches' } } }
  return { text: [', and no patch makes it less.'], action: { word: 'Show', subject: 'the CVEs', link: { to: '/security/cves' } } }
}

const colors: Record<ReturnType<typeof bandOf>, Ink | undefined> = { critical: 'red', high: 'orange', medium: 'yellow', low: undefined }

function riskState(security: SecurityOverview): State[] {
  const { totals, attackedId, attackedTitle } = security
  const risk = totals?.risk ?? 0
  const color = colors[bandOf(risk)]
  if (!color) return []
  const { text, action, after } = remedy(security)
  const sentence: Sentence = ['Risk ', { text: String(risk), look: color }, ...text, ...(attackedId ? [' Attacks on ', mono(attackedId), ` in ${attackedTitle} are known.`] : [])]
  return [{ level: color === 'red' ? 'wrong' : 'look', alone: true, sentence, action, meter: { label: 'Risk', value: risk / 100, after, color } }]
}

export const security: Area = {
  title: 'Security',
  icon: 'shield',
  link: { to: '/security' },
  tabs: [
    { title: 'Overview', link: { to: '/security' } },
    { title: 'Patches', link: { to: '/security/patches' } },
    { title: 'CVEs', link: { to: '/security/cves' } },
    { title: 'Hardening', link: { to: '/security/hardening' } },
  ],
  look: ({ security }) => {
    if (!security) return
    const { scanTime, totals, harmlessPatches, failedTargets, hardeningChecked, openRules } = security
    const states = riskState(security)
    const [failed, ...others] = failedTargets
    if (failed) {
      states.push({
        level: 'look',
        sentence: [strong(others.length > 0 ? count(failedTargets.length, 'image') : failed.image || failed.title), ' could not be scanned.'],
        action: { word: 'Scan', subject: 'again', change: { case: 'scan', value: { targets: failedTargets.map(({ id }) => id) } } },
      })
    }
    if (!scanTime) states.push({ level: 'better', alone: true, sentence: ['Nobody has looked for vulnerabilities yet.'], action: { word: 'Scan', subject: 'everything', change: { case: 'scan', value: {} } } })
    else if (harmlessPatches.length > 0) states.push({ level: 'better', tab: 'Patches', sentence: [strong(count(harmlessPatches.length, 'patch', 'patches')), ` ${harmlessPatches.length === 1 ? 'is' : 'are'} there.`], action: applyAll(harmlessPatches) })
    const hardening = { level: 'better', tab: 'Hardening' } as const
    if (!hardeningChecked) states.push({ ...hardening, sentence: ['Nobody has checked yet how well Debian is protected.'], action: { word: 'Check', subject: 'the hardening', change: { case: 'checkHardening', value: {} } } })
    else if (openRules > 0) states.push({ ...hardening, sentence: [strong(count(openRules, 'rule')), ` of the hardening ${openRules === 1 ? 'is' : 'are'} open.`], action: { word: 'Show', subject: 'the open rules', link: { to: '/security/hardening' } } })
    return { sentence: scanTime ? [totals?.risk ? `Risk ${totals.risk} of 100.` : 'No vulnerability is known.'] : [], more: ['The node keeps all rules of the hardening.'], states }
  },
  owns: (change) => ['applyPatches', 'scan', 'checkHardening', 'fixHardening', 'restoreHardening', 'restorePackages'].includes(change),
}
