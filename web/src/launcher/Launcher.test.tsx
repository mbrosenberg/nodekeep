import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { BackupsStatus, ContainerList, CurrentUser, GitStatus, HostStatus, Launcher as LauncherData, LauncherTile, SecretsStatus, SecurityPosture, UpdatesStatus } from '../api/client'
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
  tile('security', 'Security', { url: '/admin/security', status: 'unknown' }),
  tile('automation', 'Automation', { url: '/admin/automation', status: 'unknown' }),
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

function show(current: CurrentUser, state: Live = live, data: LauncherData = launcher) {
  const account = { user: current, launcher: data, switchRole: vi.fn(() => Promise.resolve()), signOut: vi.fn(() => Promise.resolve()) }
  render(
    <AccountContext value={account}>
      <LiveContext value={state}>
        <Launcher />
      </LiveContext>
    </AccountContext>,
  )
  return account
}

const openbao: SecretsStatus = {
  configured: true,
  reachable: true,
  initialized: true,
  sealed: false,
  version: '2.7.4',
  mount: 'secret',
  secret_count: 6,
  message: '',
  observed_at: '2026-01-02T03:04:05Z',
}

const succeeded = { status: 'succeeded', finished_at: '2026-01-02T03:04:05Z', snapshot_id: 'a1b2c3d4', message: '' } as const
const backups = {
  status: 'healthy',
  snapshot_count: 6,
  last_backup: succeeded,
  last_restore_test: { ...succeeded, verified_file_count: 1284, duration_ms: 41_000 },
} as BackupsStatus
const updates = { status: 'ready', total_count: 3, security_count: 3, held_back_count: 0, reboot_required: true } as UpdatesStatus

function posture(status: SecurityPosture['certificate']['status'], counts?: Partial<Record<'critical' | 'high' | 'medium', number>>, failed = 0, scanner = 'ready') {
  const scan = counts && { failed_target_count: failed, counts: { critical: 0, high: 0, medium: 0, low: 0, unknown: 0, ...counts } }
  return { scanner: { status: scanner }, certificate: { status }, last_scan: scan ?? null } as SecurityPosture
}

interface State {
  secrets?: SecretsStatus | null
  posture?: SecurityPosture
  backups?: BackupsStatus
  updates?: UpdatesStatus
}

/** Serves the state of the areas that the event stream does not cover. Without one, the agent is unavailable. */
function serve(state: State) {
  const answers: Record<string, unknown> = {
    '/api/v1/admin/secrets/status': state.secrets,
    '/api/v1/admin/posture': state.posture,
    '/api/v1/admin/backups': state.backups,
    '/api/v1/admin/updates': state.updates,
  }
  const fetch = vi.fn((path: string) =>
    Promise.resolve(answers[path] ? Response.json(answers[path]) : Response.json({ detail: 'The host agent is unavailable.' }, { status: 503 })),
  )
  vi.stubGlobal('fetch', fetch)
  return fetch
}

/** Text of an admin tile, and the color of its dot. */
function summary(name: string) {
  const link = within(screen.getByRole('region', { name: 'Admin' })).getByRole('link', { name: new RegExp(`^${name}`) })
  return [link.textContent, link.querySelector('[data-tone]')?.getAttribute('data-tone')]
}

let requests: ReturnType<typeof serve>
beforeEach(() => {
  requests = serve({ secrets: openbao, backups, updates })
})

describe('Launcher', () => {
  it('shows members no trace of the administration area', () => {
    show(user('member'))
    expect(screen.getByRole('heading', { name: 'Welcome back, Sam' })).toBeTruthy()
    expect(screen.getAllByRole('link', { name: /About/ })).toHaveLength(applications.length)
    expect(screen.queryByRole('region', { name: 'Admin' })).toBeNull()
    expect(document.querySelector('a[href^="/admin"]')).toBeNull()
    expect(document.body.textContent).not.toContain('nodekeep-admins')
    expect(requests).not.toHaveBeenCalled()
  })

  it('shows administrators live summaries', async () => {
    show(user('admin'))
    await waitFor(() => expect(summary('Security')).toEqual(['SecurityOpenBao unsealed · 6 secrets', 'ok']))
    await waitFor(() => expect(summary('Automation')).toEqual(['AutomationBackup verified · 3 updates', 'warn']))
    expect(summary('Apps')).toEqual(['Apps1 failed · 2 running', 'fail'])
    expect(summary('Host')).toEqual(['HostCPU 12% · RAM 55%', 'ok'])
    expect(summary('Platform')).toEqual(['PlatformGit synced · 1 drift', 'warn'])
  })

  it.each<[string, SecretsStatus | null, string, string]>([
    ['sealed', { ...openbao, sealed: true, secret_count: null }, 'OpenBao sealed', 'warn'],
    ['unreachable', { ...openbao, reachable: false, secret_count: null }, 'OpenBao unreachable', 'fail'],
    ['not initialized', { ...openbao, initialized: false, secret_count: null }, 'OpenBao not initialized', 'warn'],
    ['closed to the agent', { ...openbao, secret_count: null }, 'OpenBao needs attention', 'warn'],
    ['not set up', { ...openbao, configured: false, reachable: false, secret_count: null }, 'OpenBao is not set up', 'muted'],
    ['one secret', { ...openbao, secret_count: 1 }, 'OpenBao unsealed · 1 secret', 'ok'],
    ['agent down', null, 'Agent unavailable', 'warn'],
  ])('describes OpenBao: %s', async (_name, status, label, tone) => {
    serve({ secrets: status })
    show(user('admin'))
    await waitFor(() => expect(summary('Security')).toEqual([`Security${label}`, tone]))
  })

  it.each<[string, SecurityPosture, string, string]>([
    ['critical findings', posture('valid', { critical: 2, high: 1 }), 'OpenBao unsealed · 2 critical', 'fail'],
    ['findings', posture('valid', { high: 1, medium: 4 }), 'OpenBao unsealed · 1 high', 'warn'],
    ['no findings', posture('valid', {}), 'OpenBao unsealed · no findings', 'ok'],
    ['no scan', posture('valid'), 'OpenBao unsealed · 6 secrets', 'ok'],
    ['an expired certificate', posture('expired', { high: 1 }), 'OpenBao unsealed · certificate expired', 'fail'],
    ['an old certificate', posture('expiring'), 'OpenBao unsealed · certificate expiring', 'warn'],
    ['critical findings and an old certificate', posture('expiring', { critical: 2 }), 'OpenBao unsealed · 2 critical', 'fail'],
    ['a certificate that cannot be read', posture('unavailable', {}), 'OpenBao unsealed · certificate unknown', 'warn'],
    ['images that could not be scanned', posture('valid', {}, 3), 'OpenBao unsealed · scan incomplete', 'warn'],
    ['a failed scan after a good one', posture('valid', { medium: 1 }, 0, 'degraded'), 'OpenBao unsealed · scan incomplete', 'warn'],
    ['critical findings in a part of the images', posture('valid', { critical: 1 }, 3, 'degraded'), 'OpenBao unsealed · 1 critical', 'fail'],
  ])('describes the posture: %s', async (_name, state, label, tone) => {
    serve({ secrets: openbao, posture: state })
    show(user('admin'))
    await waitFor(() => expect(summary('Security')).toEqual([`Security${label}`, tone]))
  })

  const none = { ...updates, total_count: 0, security_count: 0, reboot_required: false }
  it.each<[string, BackupsStatus, UpdatesStatus, string, string]>([
    ['all is well', backups, none, 'Backup verified · up to date', 'ok'],
    ['regular updates', backups, { ...none, total_count: 1 }, 'Backup verified · 1 update', 'info'],
    ['regular updates and a reboot', backups, { ...none, total_count: 1, reboot_required: true }, 'Backup verified · reboot required', 'warn'],
    ['reboot', backups, { ...none, reboot_required: true }, 'Backup verified · reboot required', 'warn'],
    ['no apt', backups, { ...none, status: 'unavailable' }, 'Backup verified · updates unknown', 'muted'],
    ['not set up', { ...backups, status: 'not_configured' }, none, 'No backups · up to date', 'muted'],
    ['no restic', { ...backups, status: 'unavailable' }, none, 'Backups unavailable · up to date', 'warn'],
    ['empty repository', { ...backups, snapshot_count: 0, last_backup: null, last_restore_test: null }, none, 'No backup yet · up to date', 'warn'],
    ['never tested', { ...backups, last_restore_test: null }, none, 'Backup not tested · up to date', 'warn'],
    ['failed backup', { ...backups, status: 'degraded', last_backup: { ...succeeded, status: 'failed' } }, none, 'Backup failed · up to date', 'fail'],
    [
      'failed test',
      { ...backups, status: 'degraded', last_restore_test: { ...succeeded, status: 'failed', verified_file_count: 0, duration_ms: 1 } },
      none,
      'Restore test failed · up to date',
      'fail',
    ],
  ])('describes backups and updates: %s', async (_name, backups, updates, label, tone) => {
    serve({ backups, updates })
    show(user('admin'))
    await waitFor(() => expect(summary('Automation')).toEqual([`Automation${label}`, tone]))
  })

  it('shows only the most urgent part of the automation status on small screens', async () => {
    show(user('admin'))
    await waitFor(() => expect(summary('Automation')).toEqual(['AutomationBackup verified · 3 updates', 'warn']))
    const parts = [...screen.getByRole('link', { name: /Automation/ }).querySelectorAll('span')].filter((part) => part.childElementCount === 0 && part.textContent)
    expect(parts.map((part) => [part.textContent, part.className.includes('max-sm:hidden')])).toEqual([['Backup verified', true], [' · ', true], ['3 updates', false]])
  })

  it('claims nothing about backups if the agent is down', async () => {
    serve({ updates })
    show(user('admin'))
    await waitFor(() => expect(summary('Automation')).toEqual(['AutomationAgent unavailable', 'warn']))
  })

  it('still marks areas that a server announces for later', () => {
    const planned = tile('automation', 'Automation', { url: '/admin/automation', plannedMilestone: 'M9' })
    show(user('admin'), live, { groups: [{ id: 'admin', title: 'Admin', tiles: [planned] }] })
    expect(summary('Automation')).toEqual(['AutomationNot available yet · M9', 'muted'])
    expect(requests).not.toHaveBeenCalled()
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
    expect(screen.getAllByRole('link', { name: /About|failed|CPU|Git|OpenBao|Backup|Checking/ }).map((link) => link.querySelector('b')?.textContent)).toEqual(['Photos'])
    fireEvent.change(search, { target: { value: 'nothing here' } })
    expect(screen.getByText('Nothing matches “nothing here”.')).toBeTruthy()
    fireEvent.keyDown(search, { key: 'Escape' })
    expect(screen.getByRole('link', { name: /Budget/ })).toBeTruthy()
  })

  it.each([
    [1, 'lg:max-w-[312px]', 'lg:grid-cols-1'],
    [2, 'lg:max-w-[640px]', 'lg:grid-cols-2'],
    [3, '', 'lg:grid-cols-5'],
  ])('keeps %i applications together on large screens', (count, width, columns) => {
    show(user('member'), live, { groups: [{ id: 'applications', title: 'Applications', tiles: applications.slice(0, count) }] })
    const section = screen.getByRole('region', { name: 'Applications' })
    expect(section.className).toContain(width)
    expect(section.lastElementChild?.className).toContain(columns)
    // A search leaves the tiles where they are.
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'budget' } })
    expect(section.lastElementChild?.className).toContain(columns)
  })

  it('shows the key of the search field on large screens only', () => {
    show(user('member'))
    expect(screen.getByText('/').className).toMatch(/^hidden .*sm:inline-flex$/)
  })

  it('offers the role switcher in demo mode only', () => {
    show(user('admin'))
    expect(screen.queryByRole('group', { name: 'Demo role' })).toBeNull()
    const account = show(user('admin', 'demo'))
    fireEvent.click(within(screen.getByRole('group', { name: 'Demo role' })).getByRole('button', { name: 'Member' }))
    expect(account.switchRole).toHaveBeenCalledWith('member')
  })
})
