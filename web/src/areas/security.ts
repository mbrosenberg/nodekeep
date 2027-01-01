import type { SecurityOverview } from '../gen/nodekeep/v1/overview_pb'
import { bandOf, markOfRisk } from '../pages/risk-look'
import { count } from '../ui/format'
import { type Action, type Area, mono, type Sentence, type State, strong } from './area'

const colors = { critical: 'red', high: 'orange', medium: 'yellow', low: 'ash' } as const

/** What closes the most: all patches that need no second thought, or else the page that says what there is to think of. */
function patch({ harmlessPatches, otherPatches }: SecurityOverview): Action {
  if (harmlessPatches.length > 0) return { word: harmlessPatches.length > 1 ? 'Apply all patches' : 'Apply patch', subject: 'for the node and the apps', change: { case: 'applyPatches', value: { patchIds: harmlessPatches } } }
  return otherPatches > 0 ? { word: 'Show', subject: 'the patches', link: { to: '/security/patches' } } : { word: 'Show', subject: 'the CVEs', link: { to: '/security/cves' } }
}

function riskState(security: SecurityOverview): State | undefined {
  const { risk = 0, patchedRisk = 0 } = security.totals ?? {}
  const level = markOfRisk(risk)
  if (level !== 'wrong' && level !== 'look') return
  const color = colors[bandOf(risk)]
  const sentence: Sentence = [
    'Risk ',
    color === 'ash' ? strong(String(risk)) : { text: String(risk), look: color },
    ...(patchedRisk < risk ? [', and ', strong(String(patchedRisk)), ' with all patches.'] : [', and no patch makes it less.']),
    ...(security.attackedId ? [' Attacks on ', mono(security.attackedId), ` in ${security.attackedTitle} are known.`] : []),
  ]
  return { level, alone: true, sentence, action: patch(security), meter: { label: 'Risk', value: risk / 100, after: patchedRisk < risk ? patchedRisk / 100 : undefined, color } }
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
    const states: State[] = []
    const risk = riskState(security)
    if (risk) states.push(risk)
    const [failed, ...others] = failedTargets
    if (failed) {
      states.push({
        level: 'look',
        sentence: [strong(others.length > 0 ? count(failedTargets.length, 'image') : failed.image || failed.title), ' could not be scanned.'],
        action: { word: 'Scan', subject: 'again', change: { case: 'scan', value: { targets: failedTargets.map(({ id }) => id) } } },
      })
    }
    if (!scanTime) states.push({ level: 'better', alone: true, sentence: ['Nobody has looked for vulnerabilities yet.'], action: { word: 'Scan', subject: 'everything', change: { case: 'scan', value: {} } } })
    else if (harmlessPatches.length > 0) states.push({ level: 'better', tab: 'Patches', sentence: [strong(count(harmlessPatches.length, 'patch', 'patches')), ` ${harmlessPatches.length === 1 ? 'is' : 'are'} there.`], action: patch(security) })
    const hardening = { level: 'better', tab: 'Hardening' } as const
    if (!hardeningChecked) states.push({ ...hardening, sentence: ['Nobody has checked yet how well Debian is protected.'], action: { word: 'Check', subject: 'the hardening', change: { case: 'checkHardening', value: {} } } })
    else if (openRules > 0) states.push({ ...hardening, sentence: [strong(count(openRules, 'rule')), ` of the hardening ${openRules === 1 ? 'is' : 'are'} open.`], action: { word: 'Show', subject: 'the open rules', link: { to: '/security/hardening' } } })
    return { sentence: scanTime ? [totals?.risk ? `Risk ${totals.risk} of 100.` : 'No vulnerability is known.'] : [], more: ['The node keeps all rules of the hardening.'], states }
  },
  owns: (change) => ['applyPatches', 'scan', 'checkHardening', 'fixHardening', 'restoreHardening', 'restorePackages'].includes(change),
}
