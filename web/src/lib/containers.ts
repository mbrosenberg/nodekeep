import type { Container, ContainerList, HostStatus, Launcher, LauncherTile } from '../api/client'
import { percent } from './format'
import { usageTone, type Tone } from './tones'

export interface Status {
  tone: Tone
  label: string
}

/** Summarizes state and health of a container. */
export function containerStatus({ state, health }: Pick<Container, 'state' | 'health'>): Status {
  switch (state) {
    case 'running':
      if (health === 'unhealthy') return { tone: 'fail', label: 'Unhealthy' }
      if (health === 'starting') return { tone: 'info', label: 'Starting' }
      return { tone: 'ok', label: 'Running' }
    case 'restarting':
      return { tone: 'fail', label: 'Restarting' }
    case 'dead':
      return { tone: 'fail', label: 'Dead' }
    case 'paused':
      return { tone: 'warn', label: 'Paused' }
    case 'created':
    case 'exited':
    case 'removing':
      return { tone: 'muted', label: 'Stopped' }
    case 'unknown':
      return { tone: 'muted', label: 'Unknown' }
  }
}

/**
 * The launcher application that a stack belongs to. Both have the same name by
 * convention.
 */
export function applicationOf(stack: string, launcher: Launcher | undefined): LauncherTile | undefined {
  return launcher?.groups.find((group) => group.id === 'applications')?.tiles.find((tile) => tile.id === stack)
}

/** One line about all containers, for the launcher. */
export function summarizeContainers(list: ContainerList): Status {
  if (!list.docker_available) return { tone: 'warn', label: 'Docker unavailable' }
  const count = (...tones: Tone[]) => list.containers.filter((container) => tones.includes(containerStatus(container).tone)).length
  const failed = count('fail')
  const running = count('ok', 'info')
  if (failed > 0) return { tone: 'fail', label: `${failed} failed · ${running} running` }
  return { tone: running > 0 ? 'ok' : 'muted', label: `${running} running` }
}

/** One line about the host, for the launcher. */
export function summarizeHost(host: HostStatus): Status {
  const memory = percent(host.memory.used_bytes, host.memory.total_bytes)
  const disk = percent(host.root_disk.used_bytes, host.root_disk.total_bytes)
  return { tone: usageTone(Math.max(memory, disk)), label: `CPU ${Math.round(host.cpu_percent)}% · RAM ${Math.round(memory)}%` }
}
