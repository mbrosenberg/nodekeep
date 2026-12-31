import type { Change } from '../api'
import { type NodeService, ServiceAction, ServiceState } from '../gen/nodekeep/v1/node_pb'
import type { ScanTarget } from '../gen/nodekeep/v1/security_pb'
import type { Container, Workload } from '../gen/nodekeep/v1/workload_pb'
import type { Word } from '../ui/action'
import { runs } from './container-state'

/** What a button can do now. */
export interface Offer {
  word: Word
  change: Change
}

export interface Powered {
  workload: string
  containers: Container[]
  /** Whether it is about one container, and not about the whole workload. */
  single?: boolean
  canStop: boolean
  /** Whether it can start although its containers are gone. */
  gone?: boolean
}

/** What starts, restarts, and stops a workload or one of its containers. The most important comes first. */
export function powerOf({ workload, containers, single, canStop, gone }: Powered): Offer[] {
  const target = { workload, container: single ? (containers[0]?.name ?? '') : '' }
  const running = containers.some(runs)
  const offers: Offer[] = []
  if (running) offers.push({ word: 'Restart', change: { case: 'restart', value: target } })
  if (running && canStop) offers.push({ word: 'Stop', change: { case: 'stop', value: target } })
  if (!containers.every(runs) || (gone && containers.length === 0)) {
    const start: Offer = { word: 'Start', change: { case: 'start', value: target } }
    // Others can have stopped because they have done their job.
    if (containers.some(({ failed }) => failed)) offers.unshift(start)
    else offers.push(start)
  }
  return offers
}

/** What starts, restarts, and stops a service of the node. */
export function powerOfService({ name, state, canRestart, canStop }: NodeService): Offer[] {
  const offer = (word: Word, action: ServiceAction): Offer => ({ word, change: { case: 'controlService', value: { name, action } } })
  if (state === ServiceState.STOPPED) return [offer('Start', ServiceAction.START)]
  const offers: Offer[] = []
  if (canRestart) offers.push(offer('Restart', ServiceAction.RESTART))
  if (canStop) offers.push(offer('Stop', ServiceAction.STOP))
  return offers
}

/** Those of some workloads that run and have a newer version which needs no second thought. */
export function updatable(workloads: Workload[], targets: ScanTarget[]) {
  const small = targets.filter(({ update }) => update && !update.major && !update.doubt)
  return workloads.filter(({ name, containers }) => containers.some(runs) && small.some((target) => target.workloads.includes(name)))
}
