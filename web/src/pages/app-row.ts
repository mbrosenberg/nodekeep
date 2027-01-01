import { timestampMs } from '@bufbuild/protobuf/wkt'
import { SubjectKind, type Run } from '../gen/nodekeep/v1/change_pb'
import type { ScanTarget } from '../gen/nodekeep/v1/security_pb'
import type { Container, Workload } from '../gen/nodekeep/v1/workload_pb'
import { doingOf, isAbout, wentBack } from '../runs'
import { count, isToday, nameOf, onDay, when } from '../ui/format'
import type { MarkKind } from '../ui/mark'
import { runs, stateOfAll } from './container-state'

const minutes: Record<string, number> = { second: 1 / 60, minute: 1, hour: 60, day: 1440, week: 10_080, month: 43_800, year: 525_600 }

/** Returns how long the container that started last has run, such as "41 days", as Docker tells it. */
export function runsFor(containers: Container[]) {
  const times = containers.filter(runs).flatMap(({ status }) => {
    const [, text, unit = ''] = /^Up ((?:About an?|Less than a|\d+) (\w+?)s?)\b/.exec(status) ?? []
    return text ? [{ text, length: (Number.parseInt(text) || 1) * (minutes[unit] ?? 0) }] : []
  })
  const [shortest] = times.sort((a, b) => a.length - b.length)
  return shortest?.text.replace(/^[AL]/, (letter) => letter.toLowerCase()) ?? ''
}

/** Says how an app is, and since when or why. */
export function stateOfApp(workload: Workload): { mark: MarkKind; text: string; more: string } {
  const state = stateOfAll(workload)
  if (state.mark === 'good') {
    const time = runsFor(workload.containers)
    return { mark: 'good', text: 'Runs', more: time && `for ${time}` }
  }
  if (state.mark !== 'off' || !workload.stopTime) return { ...state, more: workload.problem }
  const who = workload.stoppedByUser ? 'you' : nameOf(workload.stoppedBy)
  return { mark: 'off', text: who ? `Stopped by ${who}` : 'Stopped', more: isToday(workload.stopTime) ? when(workload.stopTime) : onDay(workload.stopTime) }
}

/** The container that people open, or else the first one. Its version is that of the app. */
export const mainOf = ({ containers, routes }: Workload) => containers.find(({ name }) => name === routes[0]?.container) ?? containers[0]

/** What is about the containers of an app, in the order of its page: what the app itself is stands before what it needs. */
export const mainFirst = <T>(rows: readonly T[], app: Workload | undefined, containerOf: (row: T) => string) => {
  const main = app && mainOf(app)?.name
  return rows.toSorted((a, b) => Number(containerOf(b) === main) - Number(containerOf(a) === main))
}

/** The last update of an app, if nothing is left of it. */
export function failedUpdateOf(ended: readonly Run[], app: string) {
  const last = ended.find((run) => doingOf(run).startsWith('Updating') && isAbout(run, { kind: SubjectKind.WORKLOAD, name: app }))
  if (!last?.endTime || !wentBack(last)) return
  const [only, ...others] = last.differences
  return { id: last.id, text: `${only?.after && others.length === 0 ? only.after : 'The update'} went back ${when(last.endTime)}` }
}

/** Says how many apps there are and run, and when Nodekeep has looked for newer versions. */
export function summaryOf(apps: Workload[], targets: ScanTarget[]) {
  if (apps.length === 0) return
  const running = apps.filter(({ containers }) => containers.some(runs)).length
  const run = running === apps.length ? (running === 1 ? 'and it runs' : 'all run') : running === 0 ? 'none runs' : `${running} ${running === 1 ? 'runs' : 'run'}`
  const looked = targets
    .filter(({ workloads }) => apps.some(({ name }) => workloads.includes(name)))
    .flatMap(({ versionCheck }) => versionCheck?.checkTime ?? [])
    .toSorted((a, b) => timestampMs(b) - timestampMs(a))[0]
  return `${count(apps.length, 'app')}, ${run}. ${looked ? `Looked for new versions ${when(looked)}.` : 'Nodekeep has not looked for new versions yet.'}`
}
