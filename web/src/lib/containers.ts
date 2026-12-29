import type { Container, ContainerList, HostStatus, LauncherTile } from '../api/client'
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

/** Containers of one Compose project, or a single container without one. */
export interface Stack {
  id: string
  name: string
  icon?: string
  /** Address of the launcher application, if the stack belongs to one. */
  host?: string
  application: boolean
  status: Status
  containers: Container[]
  memoryBytes: number | null
  /** Null unless every container has a limit, as far as that is known. */
  memoryLimitBytes: number | null
}

/** The worst status, or a mixed one if only some of the containers are running. */
function combine(statuses: Status[]): Status {
  const worst = severity.flatMap((tone) => statuses.filter((status) => status.tone === tone))[0]
  if (!worst) return { tone: 'muted', label: 'Unknown' }
  if (worst.tone === 'muted' && statuses.some(({ tone }) => tone === 'ok')) return { tone: 'warn', label: 'Partly running' }
  return worst
}

const severity: Tone[] = ['fail', 'warn', 'info', 'muted', 'ok']

function sum(values: (number | null)[]): number | null {
  const known = values.filter((value) => value !== null)
  return known.length > 0 ? known.reduce((total, value) => total + value, 0) : null
}

export function groupStacks(containers: Container[], applications: LauncherTile[]): Stack[] {
  const groups = new Map<string, Container[]>()
  for (const container of containers) {
    const id = container.stack || container.name
    groups.set(id, [...(groups.get(id) ?? []), container])
  }
  const order = new Map(applications.map((tile, index) => [tile.id, index]))
  return [...groups]
    .map(([id, members]): Stack => {
      const tile = applications.find((application) => application.id === id)
      // A container that is not running reports neither usage nor a limit.
      const limits = members
        .filter((container) => container.memory_bytes !== null || container.memory_limit_bytes !== null)
        .map((container) => container.memory_limit_bytes)
      return {
        id,
        name: tile?.name ?? id,
        icon: tile?.icon,
        host: tile && new URL(tile.url).host,
        application: members.some((container) => container.group === 'application'),
        status: combine(members.map(containerStatus)),
        containers: members,
        memoryBytes: sum(members.map((container) => container.memory_bytes)),
        memoryLimitBytes: limits.includes(null) ? null : sum(limits),
      }
    })
    .sort((a, b) => (order.get(a.id) ?? Infinity) - (order.get(b.id) ?? Infinity) || a.name.localeCompare(b.name))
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
