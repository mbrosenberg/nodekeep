import type { ServicesOverview } from '../gen/nodekeep/v1/overview_pb'
import type { Workload } from '../gen/nodekeep/v1/workload_pb'
import { count } from '../ui/format'
import type { MarkKind } from '../ui/mark'
import { runs, stateOfAll } from './container-state'

const [megabyte, gigabyte] = [1024 ** 2, 1024 ** 3]

/** Returns the name of a computer without its revision, such as "Raspberry Pi 5 Model B". */
export const hardwareOf = (model: string) => model.replace(/ Rev [\d.]+$/, '')

/** Returns the name that people use, such as "Raspberry Pi 5". */
export const shortModelOf = (model: string) => hardwareOf(model).replace(/^(Raspberry Pi \d+) Model B$/, '$1')

/** Returns for example "Debian 13" for "Debian GNU/Linux 13 (trixie)". */
export const systemOf = (name: string) => name.replace(' GNU/Linux', '').replace(/ \([^()]*\)$/, '')

/** Returns how many bytes of memory are built in. The system sees less, because the firmware keeps some. */
export function builtIn(memory: bigint) {
  const step = memory > gigabyte ? gigabyte : 256 * megabyte
  return Math.ceil(Number(memory) / step) * step
}

/** Returns how wide the words of a processor are, such as "64 bit" for "arm64". */
export const bitsOf = (architecture: string) => (/64|s390x/.test(architecture) ? '64 bit' : '32 bit')

/** Returns an address without the length of its network. */
export const plainAddress = (address: string) => address.replace(/\/\d+$/, '')

/** What a fact about the node says: its value, and what belongs to it with the sign of that. */
export interface NodeFact {
  value: string
  more: string
  mark?: MarkKind
}

/** Says how many services of Nodekeep run. One that somebody has stopped is no problem. */
export function platformFact(platform: readonly Workload[]): NodeFact {
  const broken = platform.filter((workload) => stateOfAll(workload).mark === 'wrong')
  const stopped = platform.filter((workload) => !broken.includes(workload) && !workload.containers.every(runs))
  const resting = broken.length + stopped.length
  const value = resting > 0 ? `${platform.length - resting} of ${platform.length} run` : count(platform.length, 'service runs', 'services run')
  const [bad] = broken
  const [off] = stopped
  if (bad) return { value, mark: 'wrong', more: broken.length > 1 ? `${broken.length} do not work` : `${bad.title} does not work` }
  if (off) return { value, mark: 'off', more: stopped.length > 1 ? `${stopped.length} are stopped` : `${off.title} is stopped` }
  return { value, more: 'What your apps need' }
}

/** Says what the programs of Debian do. It claims that all have a use only if Nodekeep knows that. */
export function servicesFact({ running, listening, portsUnknown, failed, unneeded, unneededStaying, unknown }: ServicesOverview): NodeFact {
  const value = `${count(running, 'runs', 'run')}, ${portsUnknown ? 'ports unknown' : count(listening, 'listens', 'listen')}`
  const unused = unneeded.length + unneededStaying
  if (failed.length > 0) return { value, mark: 'wrong', more: failed.length > 1 ? `${failed.length} have failed` : `${failed[0]} has failed` }
  if (unused > 0) return { value, mark: 'better', more: `${count(unused, 'is', 'are')} not needed here` }
  if (unknown > 0) return { value, mark: 'none', more: `${count(unknown, 'is', 'are')} unknown` }
  return { value, more: 'All have a use here' }
}
