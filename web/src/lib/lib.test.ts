import { describe, expect, it } from 'vitest'
import type { Container, ContainerList, GitStatus, Run } from '../api/client'
import { containerStatus, summarizeContainers } from './containers'
import { duration, mib, parseLog, percent, uptime } from './format'
import { stackStatus, summarizeGit } from './git'
import { latestRun } from './runs'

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

  it('does not report an unreachable engine as healthy', () => {
    const list: ContainerList = { docker_available: false, containers: [], observed_at: '' }
    expect(summarizeContainers(list)).toEqual({ tone: 'warn', label: 'Docker unavailable' })
    expect(summarizeContainers({ ...list, docker_available: true }).tone).toBe('muted')
    const stopped = container({ state: 'exited', health: 'none' })
    expect(summarizeContainers({ ...list, docker_available: true, containers: [stopped] })).toEqual({ tone: 'muted', label: '0 running' })
  })
})

describe('git', () => {
  const summary = (sync_state: GitStatus['sync_state'], drift_count: number | null) => {
    const { label, tone } = summarizeGit({ sync_state, drift_count } as GitStatus)
    return [label, tone]
  }

  it('reports only a synced repository without drift as ok', () => {
    expect(summary('synced', 0)).toEqual(['Git in sync', 'ok'])
    expect(summary('synced', 1)).toEqual(['Git synced · 1 drift', 'warn'])
    expect(summary('synced', null)).toEqual(['Drift unknown', 'muted'])
    expect(summary('not_synced', 0)).toEqual(['Git not synced yet', 'muted'])
    expect(summary('not_synced', 2)).toEqual(['Not synced · 2 drift', 'warn'])
    expect(summary('dirty', 0)[1]).toBe('warn')
    expect(summary('failed', 0)[1]).toBe('fail')
    expect(summary('not_configured', null)[1]).toBe('muted')
  })

  it('does not guess the drift of a stack', () => {
    expect(stackStatus({ drift: null })).toEqual({ tone: 'muted', label: 'Unknown' })
    expect(stackStatus({ drift: 'in_sync' }).tone).toBe('ok')
  })
})

describe('runs', () => {
  it('does not revive a run that has ended', () => {
    const running = { id: '1', status: 'running', finished_at: null } as Run
    const finished = { id: '1', status: 'succeeded', finished_at: '2026-01-02T03:04:05Z' } as Run
    expect(latestRun(undefined, running)).toBe(running)
    expect(latestRun(running, finished)).toBe(finished)
    expect(latestRun(finished, running)).toBe(finished)
  })
})
