import type { Change } from '../api'
import { type NodeService, ServiceAction, ServiceState } from '../gen/nodekeep/v1/node_pb'
import type { ScanTarget } from '../gen/nodekeep/v1/security_pb'
import type { Container, Workload } from '../gen/nodekeep/v1/workload_pb'
import type { Word } from '../ui/words'
import { isBroken, runs, stateOf } from './container-state'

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
  /** Whether it does not work although its containers run. */
  broken?: boolean
}

/** Which buttons a place shows, or all. A page and a row have the one that the state calls for, if there is one, and the others in their menu. */
export type Part = 'row' | 'menu'

/** What the buttons need to know about a whole app. */
export const powerOfApp = (app: Workload): Powered => ({ workload: app.name, containers: app.containers, canStop: app.canStop, broken: isBroken(app), gone: app.interruption?.incomplete })

/** The offers for a part of a page or a row. needed is what the state calls for. */
export function partOf(offers: Offer[], part?: Part, needed?: Word) {
  switch (part) {
    case 'row':
      return offers.filter(({ word }) => word === needed)
    case 'menu':
      return offers.filter(({ word }) => word !== needed)
    default:
      return offers
  }
}

/** What gets containers to work again that do not. */
export function neededOf({ containers, broken, gone }: Powered): Word | undefined {
  if (!containers.every(runs) || (gone && containers.length === 0)) return 'Start'
  return broken || containers.some((container) => stateOf(container).mark === 'wrong') ? 'Restart' : undefined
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
