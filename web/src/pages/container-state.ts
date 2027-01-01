import { type Container, ContainerHealth, ContainerState, type Workload } from '../gen/nodekeep/v1/workload_pb'
import type { MarkKind } from '../ui/mark'

export const runs = (container: Container) => container.state === ContainerState.RUNNING || container.state === ContainerState.RESTARTING

export function stateOf(container: Container): { mark: MarkKind; text: string } {
  switch (container.state) {
    case ContainerState.RUNNING:
      if (container.health === ContainerHealth.UNHEALTHY) return { mark: 'wrong', text: 'unhealthy' }
      if (container.health === ContainerHealth.STARTING) return { mark: 'running', text: 'starting' }
      return { mark: 'good', text: container.health === ContainerHealth.HEALTHY ? 'healthy' : 'runs' }
    case ContainerState.RESTARTING:
      return { mark: 'wrong', text: 'restarting' }
    case ContainerState.DEAD:
      return { mark: 'wrong', text: 'dead' }
    case ContainerState.PAUSED:
      return { mark: 'look', text: 'paused' }
    default:
      if (container.failed) return { mark: 'wrong', text: 'failed' }
      return { mark: 'off', text: 'stopped' }
  }
}

/** Whether a workload has a problem that a start of its containers can solve. One that waits for a disk goes on waiting. */
export const isBroken = ({ problem, waitsForDisk }: Workload) => problem !== '' && !waitsForDisk

const order: MarkKind[] = ['wrong', 'look', 'running', 'good', 'off']

/**
 * The state of a workload is the one of its container that needs most attention. It can have a
 * problem although all of them run, such as an address that does not answer.
 */
export function stateOfAll({ containers, problem }: Workload): { mark: MarkKind; text: string } {
  const states = containers.map(stateOf).sort((a, b) => order.indexOf(a.mark) - order.indexOf(b.mark))
  const first = states[0] ?? { mark: 'wrong', text: 'missing' }
  if (problem && first.mark !== 'wrong') return { mark: 'wrong', text: 'does not work' }
  if (first.mark !== 'off' && states.some((state) => state.mark === 'off')) return { mark: 'look', text: 'partly stopped' }
  return first
}
