import { type Container, ContainerHealth, ContainerState } from '../gen/nodekeep/v1/workload_pb'
import type { Tone } from '../ui/parts'

export const runs = (container: Container) => container.state === ContainerState.RUNNING || container.state === ContainerState.RESTARTING

export function stateOf(container: Container): { tone: Tone; text: string } {
  switch (container.state) {
    case ContainerState.RUNNING:
      if (container.health === ContainerHealth.UNHEALTHY) return { tone: 'critical', text: 'unhealthy' }
      if (container.health === ContainerHealth.STARTING) return { tone: 'running', text: 'starting' }
      return { tone: 'good', text: container.health === ContainerHealth.HEALTHY ? 'healthy' : 'runs' }
    case ContainerState.RESTARTING:
      return { tone: 'critical', text: 'restarting' }
    case ContainerState.DEAD:
      return { tone: 'critical', text: 'dead' }
    case ContainerState.PAUSED:
      return { tone: 'medium', text: 'paused' }
    default:
      return { tone: 'muted', text: 'stopped' }
  }
}

const order: Tone[] = ['critical', 'medium', 'running', 'good', 'muted']

/** The state of a workload is the one of its container that needs most attention. */
export function stateOfAll(containers: Container[]): { tone: Tone; text: string } {
  const states = containers.map(stateOf).sort((a, b) => order.indexOf(a.tone) - order.indexOf(b.tone))
  const first = states[0] ?? { tone: 'critical', text: 'missing' }
  if (first.tone !== 'muted' && states.some((state) => state.tone === 'muted')) return { tone: 'medium', text: 'partly stopped' }
  return first
}
