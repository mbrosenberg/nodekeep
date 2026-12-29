import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { ContainerList, CurrentUser, GitStatus, HostStatus, Launcher as LauncherData, LauncherTile } from '../api/client'
import { AccountContext } from '../lib/account'
import { initialLive, LiveContext, type Live } from '../lib/live'
import { Launcher } from './Launcher'

function tile(id: string, name: string, extra: Partial<LauncherTile> = {}): LauncherTile {
  return { id, name, description: `About ${name}`, url: `https://${id}.home.example.dev/`, status: 'running', requiresStepUp: false, ...extra }
}

const applications = [tile('budget', 'Budget'), tile('photos', 'Photos'), tile('docs', 'Docs')]
const adminTiles = [
  tile('apps', 'Apps', { url: '/admin/apps', status: 'unknown' }),
  tile('host', 'Host', { url: '/admin/host', status: 'unknown' }),
  tile('security', 'Security', { url: '/admin/security', status: 'unknown', plannedMilestone: 'M3/M4' }),
  tile('automation', 'Automation', { url: '/admin/automation', status: 'unknown', plannedMilestone: 'M4' }),
  tile('platform', 'Platform', { url: '/admin/platform', status: 'unknown' }),
]
// Contains admin tiles even for members, to test that the interface checks too.
const launcher: LauncherData = {
  groups: [
    { id: 'applications', title: 'Applications', tiles: applications },
    { id: 'admin', title: 'Admin', tiles: adminTiles },
  ],
  instance: { baseDomain: 'home.example.dev', version: '1.2.3', adminGroup: 'nodekeep-admins', hostname: 'node.example.net', os: 'Debian 13' },
}

function user(role: 'admin' | 'member', method: 'oidc' | 'demo' = 'oidc'): CurrentUser {
  return {
    id: role,
    displayName: role === 'admin' ? 'Alex' : 'Sam',
    roles: [role],
    authentication: { method, passkey: true, authenticatedAt: '2026-01-02T03:04:05Z', stepUp: { active: false } },
  }
}

const container = { state: 'running', health: 'healthy' } as const
const live: Live = {
  ...initialLive,
  connection: 'live',
  apps: { docs: 'stopped' },
  git: { sync_state: 'synced', drift_count: 1 } as GitStatus,
  containers: { docker_available: true, observed_at: '', containers: [container, container, { state: 'restarting', health: 'unhealthy' }] } as ContainerList,
  host: {
    receivedAt: Date.now(),
    value: {
      cpu_percent: 12,
      memory: { total_bytes: 100, used_bytes: 55, available_bytes: 45 },
      root_disk: { total_bytes: 100, used_bytes: 3, available_bytes: 97 },
    } as HostStatus,
  },
}

function show(current: CurrentUser, state: Live = live) {
  const account = { user: current, launcher, switchRole: vi.fn(() => Promise.resolve()), signOut: vi.fn(() => Promise.resolve()) }
  render(
    <AccountContext value={account}>
      <LiveContext value={state}>
        <Launcher />
      </LiveContext>
    </AccountContext>,
  )
  return account
}

describe('Launcher', () => {
  it('shows members no trace of the administration area', () => {
    show(user('member'))
    expect(screen.getByRole('heading', { name: 'Welcome back, Sam' })).toBeTruthy()
    expect(screen.getAllByRole('link', { name: /About/ })).toHaveLength(applications.length)
    expect(screen.queryByRole('region', { name: 'Admin' })).toBeNull()
    expect(document.querySelector('a[href^="/admin"]')).toBeNull()
    expect(document.body.textContent).not.toContain('nodekeep-admins')
  })

  it('shows administrators live summaries, and nothing green for areas that do not exist yet', () => {
    show(user('admin'))
    const admin = within(screen.getByRole('region', { name: 'Admin' }))
    const summary = (name: string) => {
      const link = admin.getByRole('link', { name: new RegExp(`^${name}`) })
      return [link.textContent, link.querySelector('[data-tone]')?.getAttribute('data-tone')]
    }
    expect(summary('Apps')).toEqual(['Apps1 failed · 2 running', 'fail'])
    expect(summary('Host')).toEqual(['HostCPU 12% · RAM 55%', 'ok'])
    expect(summary('Security')).toEqual(['SecurityNot available yet · M3/M4', 'muted'])
    expect(summary('Automation')).toEqual(['AutomationNot available yet · M4', 'muted'])
    expect(summary('Platform')).toEqual(['PlatformGit synced · 1 drift', 'warn'])
  })

  it('does not claim health before data arrives or when the agent fails', () => {
    show(user('admin'), { ...initialLive, hostError: 'The host agent is unavailable.' })
    expect(screen.getByRole('link', { name: /^Apps/ }).textContent).toBe('AppsChecking…')
    expect(screen.getByRole('link', { name: /^Host/ }).textContent).toBe('HostAgent unavailable')
    expect(screen.getByRole('link', { name: /^Platform/ }).textContent).toBe('PlatformChecking…')
    expect(document.querySelector('[data-tone="ok"]')).toBeNull()
  })

  it('stops showing old data as current', () => {
    vi.useFakeTimers()
    const tone = () => screen.getByRole('link', { name: /^Host/ }).querySelector('[data-tone]')?.getAttribute('data-tone')
    show(user('admin'), { ...live, host: live.host && { ...live.host, receivedAt: Date.now() } })
    expect(tone()).toBe('ok')
    act(() => void vi.advanceTimersByTime(60_000))
    expect(tone()).toBe('warn')
    vi.useRealTimers()
  })

  it('marks an application that stopped after the page loaded', () => {
    show(user('member'))
    expect(screen.getByRole('link', { name: /Docs/ }).textContent).toContain('Not running')
    expect(screen.getByRole('link', { name: /Budget/ }).textContent).not.toContain('running')
  })

  it('filters tiles while typing, and focuses the search field with /', () => {
    show(user('admin'))
    const search = screen.getByRole('searchbox')
    fireEvent.keyDown(document.body, { key: '/' })
    expect(document.activeElement).toBe(search)

    fireEvent.change(search, { target: { value: ' PHOTO ' } })
    expect(screen.getAllByRole('link', { name: /About|Not available|failed|CPU|Git/ }).map((link) => link.querySelector('b')?.textContent)).toEqual(['Photos'])
    fireEvent.change(search, { target: { value: 'nothing here' } })
    expect(screen.getByText('Nothing matches “nothing here”.')).toBeTruthy()
    fireEvent.keyDown(search, { key: 'Escape' })
    expect(screen.getByRole('link', { name: /Budget/ })).toBeTruthy()
  })

  it('offers the role switcher in demo mode only', () => {
    show(user('admin'))
    expect(screen.queryByRole('group', { name: 'Demo role' })).toBeNull()
    const account = show(user('admin', 'demo'))
    fireEvent.click(within(screen.getByRole('group', { name: 'Demo role' })).getByRole('button', { name: 'Member' }))
    expect(account.switchRole).toHaveBeenCalledWith('member')
  })
})
