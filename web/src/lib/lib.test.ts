import { describe, expect, it } from 'vitest'
import type { Container, ContainerList } from '../api/client'
import { containerStatus, groupStacks, summarizeContainers } from './containers'
import { duration, mib, parseLog, percent, uptime } from './format'

function container(values: Partial<Container>): Container {
  return {
    id: 'a'.repeat(64),
    name: 'web',
    image: 'demo/web:1',
    status: 'Up',
    state: 'running',
    health: 'healthy',
    memory_bytes: 50,
    memory_limit_bytes: 100,
    cpu_percent: 1,
    created_at: '2026-01-02T03:04:05Z',
    stack: '',
    service: '',
    group: 'platform',
    ...values,
  }
}

describe('format', () => {
  it('formats sizes, shares, and times', () => {
    expect(mib(1012 * 2 ** 20)).toBe('1,012')
    expect([percent(1, 4), percent(5, 4), percent(1, 0)]).toEqual([25, 100, 0])
    expect([uptime(1_051_200), uptime(3_700), uptime(59)]).toEqual(['12d 4h', '1h 1m', '0m'])
    expect(duration('2026-01-02T03:00:00Z', '2026-01-02T03:02:41Z')).toBe('2m 41s')
  })

  it('separates log levels from messages', () => {
    expect(parseLog('WARN  cache is full')).toEqual({ level: 'warn', text: 'cache is full' })
    expect(parseLog('\u001b[31m[ERROR]\u001b[0m failed')).toEqual({ level: 'error', text: 'failed' })
    expect(parseLog('INFORMATION desk')).toEqual({ text: 'INFORMATION desk' })
  })
})

describe('containers', () => {
  it('reports only running, healthy containers as ok', () => {
    const states = ['created', 'running', 'paused', 'restarting', 'removing', 'exited', 'dead', 'unknown'] as const
    expect(states.filter((state) => containerStatus({ state, health: 'none' }).tone === 'ok')).toEqual(['running'])
    expect(containerStatus({ state: 'running', health: 'unhealthy' }).tone).toBe('fail')
  })

  it('groups containers and shows the worst status', () => {
    const tile = { id: 'photos', name: 'Photos', url: 'https://photos.home.example.dev/', status: 'running', requiresStepUp: false } as const
    const [photos, single] = groupStacks(
      [
        container({ name: 'cache', memory_limit_bytes: null }),
        container({ name: 'photos-web', stack: 'photos', group: 'application' }),
        container({ name: 'photos-worker', stack: 'photos', group: 'application', state: 'restarting', memory_bytes: null }),
      ],
      [tile],
    )
    expect(photos).toMatchObject({ name: 'Photos', host: 'photos.home.example.dev', application: true, memoryBytes: 50, memoryLimitBytes: 200 })
    expect(photos?.status.label).toBe('Restarting')
    expect(single).toMatchObject({ id: 'cache', application: false, memoryLimitBytes: null })
  })

  it('tells stacks that run in part from stopped ones', () => {
    const web = container({ stack: 'photos' })
    const stopped = container({ stack: 'photos', state: 'exited', health: 'none', memory_bytes: null, memory_limit_bytes: null })
    expect(groupStacks([web, stopped], [])[0]).toMatchObject({ status: { tone: 'warn', label: 'Partly running' }, memoryLimitBytes: 100 })
    expect(groupStacks([stopped], [])[0]).toMatchObject({ status: { tone: 'muted', label: 'Stopped' }, memoryLimitBytes: null })
  })

  it('does not report an unreachable engine as healthy', () => {
    const list: ContainerList = { docker_available: false, containers: [], observed_at: '' }
    expect(summarizeContainers(list)).toEqual({ tone: 'warn', label: 'Docker unavailable' })
    expect(summarizeContainers({ ...list, docker_available: true }).tone).toBe('muted')
    const stopped = container({ state: 'exited', health: 'none' })
    expect(summarizeContainers({ ...list, docker_available: true, containers: [stopped] })).toEqual({ tone: 'muted', label: '0 running' })
  })
})
