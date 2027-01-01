import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { type HealthProblem, HealthProblemKind as Kind, ServiceAction } from '../gen/nodekeep/v1/node_pb'
import type { NodeOverview } from '../gen/nodekeep/v1/overview_pb'
import { count, lasting } from '../ui/format'
import { isAboutPlatform, troubles } from './apps'
import { type Action, type Area, mono, namesOf, type Sentence, type State, strong } from './area'

/** Says for example "pi5 is up for 41 days." */
const upOf = (name: string, since?: Timestamp) => (since ? `${name} is up ${lasting(since)}.` : `${name} is up.`)

/** What a restart of the node brings. */
function waiting({ restartFor, restartForRules }: NodeOverview): Sentence {
  const things = [restartFor.length > 0 && namesOf(restartFor, 'new package'), restartForRules.length > 0 && count(restartForRules.length, 'rule of the hardening', 'rules of the hardening')].filter((thing) => thing !== false)
  return ['It has to restart for ', strong(things.join(' and ')), '.']
}

const remove = (name: string): Action => ({ word: 'Remove', subject: name, change: { case: 'removeService', value: { name } } })

/** The only service that has failed, if there is one alone. */
const failedAlone = ({ kind, subjects }: HealthProblem) => (kind === Kind.SERVICES && subjects.length === 1 ? subjects[0] : undefined)

function illness(problem: HealthProblem, unneeded: readonly string[]): State {
  const { kind, title } = problem
  // Its page says what helps.
  if (kind !== Kind.SERVICES) return { level: 'look', sentence: [strong(title), '.'], action: { word: 'Show', subject: 'the node', link: { to: '/nodes' } } }
  const state = { level: 'wrong', tab: 'Services', sentence: [strong(title), '.'] } as const
  const only = failedAlone(problem)
  if (!only) return { ...state, action: { word: 'Show', subject: 'the services', link: { to: '/nodes/services' } } }
  const about = { kind: SubjectKind.SERVICE, name: only }
  if (unneeded.includes(only)) return { ...state, about, sentence: [...state.sentence, ' Nothing here needs it.'], action: remove(only) }
  return { ...state, about, action: { word: 'Restart', subject: only, change: { case: 'controlService', value: { name: only, action: ServiceAction.RESTART } } } }
}

/** What nobody needs is only advice, because the node is fine with it. */
function unneededOf(names: readonly string[]): State {
  const state = { level: 'better', tab: 'Services' } as const
  const [only, ...others] = names
  if (only && others.length === 0) return { ...state, sentence: ['Nothing here needs the service ', mono(only), '.'], action: remove(only), about: { kind: SubjectKind.SERVICE, name: only } }
  return { ...state, sentence: [strong(namesOf(names, 'service')), ' are not needed here.'], action: { word: 'Show', subject: 'the services that nobody needs', link: { to: '/nodes/services', search: { only: 'unneeded' } } } }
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
  look: ({ node, services }) => {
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
    states.push(...troubles(brokenServices, { word: 'Show', subject: 'the platform', link: { to: '/nodes/platform' } }, 'Platform'), ...problems.map((problem) => illness(problem, services?.unneeded ?? [])))
    if (restartFor.length > 0 || restartForRules.length > 0) states.push({ level: 'look', sentence: waiting(node), action: { word: 'Restart', subject: 'the node', change: { case: 'restartNode', value: {} } } })
    if (newVersion) states.push({ level: 'better', tab: 'Platform', sentence: [strong(`Nodekeep ${newVersion}`), ' is there.'], action: { word: 'Update', subject: 'Nodekeep', change: { case: 'updateNodekeep', value: { version: newVersion } } } })
    // One that has failed has its state above.
    const failed = problems.map(failedAlone)
    const unneeded = services?.unneeded.filter((name) => !failed.includes(name)) ?? []
    if (unneeded.length > 0) states.push(unneededOf(unneeded))
    return { sentence: [upOf(hostName, bootTime)], states }
  },
  owns: (change, run, all) => ['updateNodekeep', 'followVersion', 'restoreRelease', 'restartNode', 'shutDownNode', 'changeNodeAddress', 'removeService', 'restoreService'].includes(change) || isAboutPlatform(change, run, all),
}
