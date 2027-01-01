import type { Change } from '../api'
import { type Run, SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { GetOverviewResponse, WorkloadOverview } from '../gen/nodekeep/v1/overview_pb'
import { PatchKind } from '../gen/nodekeep/v1/security_pb'
import { newest } from '../pages/patches'
import { linkToPlace } from '../pages/place-link'
import { count, nameOf } from '../ui/format'
import { type Action, type Area, doingInText, type Look, namesOf, type Sentence, type State, strong } from './area'

const isApp = (all: GetOverviewResponse, name: string) => all.apps?.apps.some((app) => app.name === name) ?? false
const workloadsOf = (run: Run) => run.subjects.filter(({ kind }) => kind === SubjectKind.WORKLOAD)

const changes: NonNullable<Change['case']>[] = ['addApp', 'editApp', 'configureApp', 'setAppVersion', 'updateWorkloads', 'upgradeDatabase', 'testDatabaseUpgrade', 'restoreAppVersion', 'repairWorkload', 'testAppEmail', 'renewSignOn']

/** Whether a run changes a service of the platform, in a way that it could change an app too. */
export const isAboutPlatform = (change: NonNullable<Change['case']>, run: Run, all: GetOverviewResponse) =>
  changes.includes(change) && change !== 'addApp' && workloadsOf(run).length > 0 && !workloadsOf(run).some(({ name }) => isApp(all, name))

/** What is wrong with an app or a service that should work, with what helps. */
export function trouble(workload: WorkloadOverview, tab?: string): State {
  const { name, title, problem, needsStart, waitsForDisk, interrupted } = workload
  const state = { level: 'wrong', alone: true, tab, about: { kind: SubjectKind.WORKLOAD, name } } as const
  const target = { workload: name, container: '' }
  if (interrupted) return { ...state, sentence: [strong(title), ' is not repaired yet after a run that was interrupted.'], action: { word: 'Try again', subject: `to repair ${title}`, change: { case: 'repairWorkload', value: { workload: name } } } }
  const sentence = [strong(title), ` does not work. ${problem}`]
  if (waitsForDisk) return { ...state, sentence, action: { word: 'Show', subject: 'the disks', link: { to: '/storage' } } }
  return { ...state, sentence, action: needsStart ? { word: 'Start', subject: title, change: { case: 'start', value: target } } : { word: 'Restart', subject: title, change: { case: 'restart', value: target } } }
}

/** What does not work, as one state. */
export function troubles(workloads: WorkloadOverview[], page: Extract<Action, { link: unknown }>, tab?: string): State[] {
  const broken = workloads.filter(({ problem, interrupted }) => problem || interrupted)
  const [only, ...others] = broken
  if (!only) return []
  if (others.length === 0) return [trouble(only, tab)]
  return [{ level: 'wrong', sentence: [strong(namesOf(broken.map(({ title }) => title), 'of them', 'of them')), ' do not work.'], action: page, tab }]
}

/** Says for example "5 run, Links is stopped by you." */
function howMany(apps: WorkloadOverview[]) {
  const running = apps.filter(({ runs }) => runs)
  const stopped = apps.filter(({ stopped }) => stopped)
  const [only, ...others] = stopped
  const run = running.length === 0 ? '' : running.length === 1 && apps.length === 1 ? `${running[0]?.title} runs` : `${running.length} ${running.length === 1 ? 'runs' : 'run'}`
  if (!only) return run && `${run}.`
  const by = only.stoppedByUser ? ' by you' : only.stoppedBy && ` by ${nameOf(only.stoppedBy)}`
  const rest = others.length > 0 ? `${stopped.length} are stopped` : `${only.title} is stopped${by}`
  return `${[run, rest].filter(Boolean).join(', ')}.`
}

/** The newer versions of apps that run, as one state for all of them. */
function newVersions(all: GetOverviewResponse): State[] {
  const apps = all.apps?.apps.filter(({ runs }) => runs) ?? []
  const offers = apps.flatMap((app) => {
    const images = all.security?.updates.flatMap(({ workload, title, patch }) => (workload === app.name && patch ? [{ title, patch }] : [])) ?? []
    return images.length > 0 ? [{ app, images }] : []
  })
  const small = offers.filter(({ images }) => images.some(({ patch }) => !patch.major && !patch.doubt))
  if (small.length > 1) {
    return [{ level: 'better', sentence: [strong(count(small.length, 'app')), ' have a newer version.'], action: { word: 'Update all', subject: 'with a newer version', change: { case: 'updateWorkloads', value: { names: small.map(({ app }) => app.name) } } } }]
  }
  const offer = small[0] ?? offers[0]
  if (!offer) return []
  const { app, images } = offer
  const about = { kind: SubjectKind.WORKLOAD, name: app.name }
  const installed = newest(images.map(({ patch }) => patch))
  const [first] = images.filter(({ patch }) => installed.includes(patch)).toSorted((a, b) => Number(b.title === app.title) - Number(a.title === app.title))
  // The page about the image says what to think of before.
  if (!first) return [{ level: 'better', sentence: ['A new version of ', strong(app.title), ' may be from somebody else.'], about, action: { word: 'Show', subject: `the new version of ${app.title}`, link: linkToPlace(images[0]?.patch.target ?? '') } }]
  const { title, patch } = first
  const sentence: Sentence = patch.kind === PatchKind.REBUILD ? [strong(title), ' was built again.'] : [strong(`${title} ${patch.to}`), ' is there.']
  return [{ level: 'better', sentence, about, action: { word: 'Update', subject: app.title, change: { case: 'setAppVersion', value: { app: app.name } } } }]
}

function look(all: GetOverviewResponse): Look | undefined {
  if (!all.apps) return
  const { apps, brokenContainers } = all.apps
  const states = troubles(apps, { word: 'Show', subject: 'the apps', link: { to: '/apps' } })
  if (brokenContainers.length > 0) {
    states.push({ level: 'look', sentence: [strong(namesOf(brokenContainers, 'container')), ` ${brokenContainers.length === 1 ? 'does' : 'do'} not work, and nobody manages ${brokenContainers.length === 1 ? 'it' : 'them'}.`], action: { word: 'Show', subject: 'what nobody manages', link: { to: '/apps', hash: 'not-managed' } } })
  }
  states.push(...newVersions(all))
  const changed = apps.filter(({ sourceChanged }) => sourceChanged)
  if (changed[0]) {
    const { name, title } = changed[0]
    states.push({ level: 'better', sentence: ['The compose.yaml of ', strong(title), ' is newer in its repository.'], action: { word: 'Show', subject: `the newer compose.yaml of ${title}`, link: { to: '/apps/$name/compose', params: { name }, search: { repository: true } } } })
  }
  if (apps.length === 0) states.push({ level: 'better', sentence: ['You host no app yet.'], action: { word: 'Add app', subject: '', link: { to: '/add-app' } } })
  return { sentence: [howMany(apps)].filter(Boolean), states }
}

export const apps: Area = {
  title: 'Apps',
  icon: 'apps',
  link: { to: '/apps' },
  also: ['/add-app', '/containers'],
  look,
  owns: (change, run, all) => changes.includes(change) && !isAboutPlatform(change, run, all),
  doing: (run, all) => {
    const [only, ...others] = workloadsOf(run)
    const app = others.length === 0 && all.apps?.apps.find(({ name }) => name === only?.name)
    return app ? [strong(app.title), ` is ${doingInText(run)}.`] : undefined
  },
}
