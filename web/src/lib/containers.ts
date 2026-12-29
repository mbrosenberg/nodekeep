import type { Container, ContainerList, HostStatus, Launcher, LauncherTile } from '../api/client'
import { percent } from './format'
import { usageTone, type Tone } from './tones'

export interface Status {
  tone: Tone
  label: string
  /** The part of the label that matters most, if there is no room for all of it. */
  main?: string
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

/** The services in deploy/platform. The ID is that of their link in the launcher configuration, and the names those that their image or container may have. */
export const platformServices = [
  { id: 'traefik', name: 'Traefik', role: 'Reverse proxy and TLS', names: ['traefik'] },
  { id: 'coredns', name: 'CoreDNS', role: 'DNS for the local network', names: ['coredns'] },
  { id: 'pocket-id', name: 'Pocket ID', role: 'Sign-in with passkeys', names: ['pocket-id'] },
  { id: 'openbao', name: 'OpenBao', role: 'Secret store', names: ['openbao'] },
  { id: 'nodekeep', name: 'Nodekeep', role: 'Web interface', names: ['nodekeep-server', 'nodekeep'] },
]

/** The last part of an image reference, without its tag and digest. */
function imageName(image: string): string {
  return (image.split('@')[0]?.split('/').at(-1) ?? '').split(':')[0] ?? ''
}

/** The platform services, each with its container if the host has one. */
export function platformStack(containers: Container[]) {
  return platformServices.map(({ id, name, role, names }) => ({
    id,
    name,
    role,
    // The name of a container says more than its image, of which there may be several.
    container: containers.find((container) => names.includes(container.name)) ?? containers.find((container) => names.includes(imageName(container.image))),
  }))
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
