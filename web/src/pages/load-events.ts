import { timestampMs } from '@bufbuild/protobuf/wkt'
import { caseOf } from '../changes'
import { type Run, RunStatus } from '../gen/nodekeep/v1/change_pb'
import type { HistoryEntry } from '../gen/nodekeep/v1/history_pb'
import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { clock, shortDay } from '../ui/format'
import type { LevelEvent } from '../ui/level-chart'
import { runs, stateOf } from './container-state'

interface Kind {
  title: string
  /** The containers of an app begin anew, so their memory is empty then. */
  starts?: true
  /** Each night has one, so it says nothing any more over a longer time. */
  nightly?: true
  /** Whose load it can explain. Without this, that of both. */
  of?: 'app' | 'node'
}

/** What can be a reason for a load. */
const kinds: Partial<Record<ReturnType<typeof caseOf>, Kind>> = {
  setAppVersion: { title: 'Update', starts: true },
  updateWorkloads: { title: 'Update', starts: true },
  applyPatches: { title: 'Update', starts: true },
  upgradeDatabase: { title: 'Update', starts: true },
  updateNodekeep: { title: 'Update', of: 'node' },
  restoreAppVersion: { title: 'Restore', starts: true },
  restoreApp: { title: 'Restore', starts: true },
  restoreFiles: { title: 'Restore', of: 'node' },
  restoreService: { title: 'Restore', of: 'node' },
  editApp: { title: 'Change', starts: true, of: 'app' },
  configureApp: { title: 'Change', starts: true, of: 'app' },
  moveData: { title: 'Move', starts: true },
  restart: { title: 'Restart', starts: true, of: 'app' },
  start: { title: 'Start', starts: true, of: 'app' },
  stop: { title: 'Stop', of: 'app' },
  backUp: { title: 'Backup', nightly: true },
  scan: { title: 'Scan', nightly: true, of: 'node' },
  cleanUp: { title: 'Clean-up', of: 'node' },
  restartNode: { title: 'Restart', of: 'node' },
}

function kindOf({ change, title }: Run) {
  // A look for new versions is a scan too, but costs nothing.
  return caseOf(change) === 'scan' && /version/i.test(title) ? undefined : kinds[caseOf(change)]
}

interface Happened {
  kind: Kind
  event: LevelEvent
}

function happened(entries: readonly HistoryEntry[], running: readonly Run[], days: number, to: 'app' | 'node'): Happened[] {
  const live = new Set(running.map(({ id }) => id))
  const ended = entries.flatMap(({ run }) => (run && !live.has(run.id) ? [run] : []))
  // One that has failed can have done a lot before. What a run has made before its change, such as a backup, belongs to that.
  const done = ended.filter(({ parentRunId, status }) => !parentRunId && (status === RunStatus.SUCCEEDED || status === RunStatus.FAILED))
  const undone = new Map(ended.map((run) => [run.undoneByRunId, kindOf(run)]))
  return [...running, ...done].flatMap((run) => {
    const before = undone.get(run.id)
    const kind = before ? { ...before, title: 'Undo' } : kindOf(run)
    if (!kind || (kind.of ?? to) !== to || !run.startTime || (kind.nightly && days > 1)) return []
    const label = `${kind.title} ${run.status === RunStatus.FAILED ? 'failed ' : ''}${days > 1 ? shortDay(run.startTime) : clock(run.startTime)}`
    return [{ kind, event: { key: run.id, time: timestampMs(run.startTime), label, isLive: live.has(run.id) } }]
  })
}

/** What has happened to an app over some days, for the pictures of its load. The entries are only about the app. */
export function eventsOfApp(entries: readonly HistoryEntry[], running: readonly Run[], days: number): { all: LevelEvent[]; starts: LevelEvent[] } {
  const found = happened(entries, running, days, 'app')
  return { all: found.map(({ event }) => event), starts: found.filter(({ kind }) => kind.starts).map(({ event }) => event) }
}

/** What has happened on the node over some days that the whole node can feel. */
export const eventsOfNode = (entries: readonly HistoryEntry[], running: readonly Run[], days: number): LevelEvent[] =>
  happened(entries, running, days, 'node').map(({ event }) => event)

/** Says which container starts again right now. */
export const startingNow = (containers: readonly Container[], now: number): LevelEvent[] =>
  containers.filter((container) => runs(container) && stateOf(container).mark === 'running').map(({ name }) => ({ key: name, time: now, label: `${name} starts again`, isLive: true }))
