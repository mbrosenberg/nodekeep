import { type Timestamp, timestampMs } from '@bufbuild/protobuf/wkt'
import { type HealthProblem, HealthProblemKind as Kind, ServiceAction } from '../gen/nodekeep/v1/node_pb'
import type { NodeOverview } from '../gen/nodekeep/v1/overview_pb'
import { count, when } from '../ui/format'
import { isAboutPlatform, troubles } from './apps'
import { type Area, namesOf, type Sentence, type State, strong } from './area'

const day = 86_400_000

/** Says for example "pi5 is up for 41 days." */
function upOf(name: string, since?: Timestamp): string {
  if (!since) return `${name} is up.`
  const days = Math.floor((Date.now() - timestampMs(since)) / day)
  return days < 1 ? `${name} is up since ${when(since)}.` : `${name} is up for ${count(days, 'day')}.`
}

/** What a restart of the node brings. */
function waiting({ restartFor, restartForRules }: NodeOverview): Sentence {
  const things = [restartFor.length > 0 && namesOf(restartFor, 'new package'), restartForRules.length > 0 && count(restartForRules.length, 'rule of the hardening', 'rules of the hardening')].filter((thing) => thing !== false)
  return ['It has to restart for ', strong(things.join(' and ')), '.']
}

function illness({ kind, title, subjects }: HealthProblem): State {
  const state = { level: 'look', sentence: [strong(title), '.'] } as const
  // Its page says what helps.
  if (kind !== Kind.SERVICES) return { ...state, action: { word: 'Show', subject: 'the node', link: { to: '/nodes' } } }
  const [only, ...others] = subjects
  return {
    ...state,
    tab: 'Services',
    action: only && others.length === 0 ? { word: 'Restart', subject: only, change: { case: 'controlService', value: { name: only, action: ServiceAction.RESTART } } } : { word: 'Show', subject: 'the services', link: { to: '/nodes/services' } },
  }
}

export const nodes: Area = {
  title: 'Nodes',
  icon: 'units',
  link: { to: '/nodes' },
  tabs: [
    { title: 'Overview', link: { to: '/nodes' } },
    { title: 'Platform', link: { to: '/nodes/platform' } },
    { title: 'Services', link: { to: '/nodes/services' } },
    { title: 'Security', link: { to: '/nodes/security' } },
    { title: 'System', link: { to: '/nodes/system' } },
    { title: 'Log', link: { to: '/nodes/log' } },
    { title: 'Terminal', link: { to: '/nodes/terminal' } },
  ],
  look: ({ node }) => {
    if (!node) return
    const { hostName, bootTime, problems, brokenServices, restartFor, restartForRules, newVersion, movedSettings, oldAddress, withoutDocker } = node
    const states: State[] = []
    if (movedSettings) {
      states.push({
        level: 'wrong',
        alone: true,
        sentence: [`${hostName} has the address `, strong(movedSettings.address), ` now. All names still lead to ${oldAddress}, so no app opens.`],
        action: { word: 'Fix', subject: 'the address of the node', change: { case: 'changeSettings', value: { settings: movedSettings } } },
      })
    }
    if (withoutDocker) states.push({ level: 'wrong', tab: 'Services', sentence: [strong('Docker'), ' does not answer, so nobody knows how the apps are.'], action: { word: 'Restart', subject: 'docker', change: { case: 'controlService', value: { name: 'docker', action: ServiceAction.RESTART } } } })
    states.push(...troubles(brokenServices, { word: 'Show', subject: 'the platform', link: { to: '/nodes/platform' } }, 'Platform'), ...problems.map(illness))
    if (restartFor.length > 0 || restartForRules.length > 0) states.push({ level: 'look', sentence: waiting(node), action: { word: 'Restart', subject: 'the node', change: { case: 'restartNode', value: {} } } })
    if (newVersion) states.push({ level: 'better', tab: 'Platform', sentence: [strong(`Nodekeep ${newVersion}`), ' is there.'], action: { word: 'Update', subject: 'Nodekeep', change: { case: 'updateNodekeep', value: { version: newVersion } } } })
    return { sentence: [upOf(hostName, bootTime)], states }
  },
  owns: (change, run, all) => ['updateNodekeep', 'followVersion', 'restoreRelease', 'restartNode', 'shutDownNode', 'changeNodeAddress', 'removeService', 'restoreService'].includes(change) || isAboutPlatform(change, run, all),
}
