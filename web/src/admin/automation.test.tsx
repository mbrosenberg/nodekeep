import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { BackupsStatus, CurrentUser, PackageUpdate, Run, UpdatesStatus } from '../api/client'
import { AccountContext } from '../lib/account'
import { initialLive, LiveContext } from '../lib/live'
import { AutomationPage } from './AutomationPage'

const at = '2026-01-02T03:04:05Z'
const applied = 'POST /api/v1/admin/updates/apply'

const user: CurrentUser = {
  id: 'admin',
  displayName: 'Alex',
  roles: ['admin'],
  authentication: { method: 'demo', passkey: true, authenticatedAt: at, stepUp: { active: false } },
}

function run(id: string, kind: string, title: string, values: Partial<Run> = {}): Run {
  return { id, kind, title, target: 'host', status: 'succeeded', actor: 'alex@example.com', initiator: 'alex@example.com', commit_sha: '', started_at: at, finished_at: at, summary: `Did ${title}`, ...values }
}

function update(name: string, values: Partial<PackageUpdate> = {}): PackageUpdate {
  return { package: name, current_version: '1.0-1', candidate_version: '1.0-2', security: true, origin: 'Debian-Security:13/stable-security', ...values }
}

class Server {
  backups: BackupsStatus = {
    status: 'healthy',
    message: '',
    repository: 'rest:https://backup.example.net/node',
    paths: ['/srv/stacks'],
    snapshot_count: 14,
    snapshots: Array.from({ length: 12 }, (_, index) => ({
      id: `${String(index).padStart(2, '0')}abcdef0123`,
      created_at: at,
      hostname: 'node.example.net',
      tags: index === 3 ? ['photos'] : ['nodekeep'],
      paths: ['/srv/stacks'],
      size_bytes: index === 0 ? 2_254_857_830 : null,
    })),
    last_backup: { finished_at: at, status: 'succeeded', snapshot_id: '00abcdef0123', message: '' },
    last_restore_test: { finished_at: at, status: 'succeeded', snapshot_id: '00abcdef0123', verified_file_count: 1284, duration_ms: 41_000, message: '' },
    schedule: { backup: 'Daily at 03:00', restore_test: '' },
    observed_at: at,
  }
  updates: UpdatesStatus = {
    status: 'ready',
    message: '',
    updates: [update('libc6'), update('openssl'), update('tzdata', { security: false, origin: 'Debian:13/stable' })],
    total_count: 3,
    security_count: 2,
    held_back_count: 1,
    reboot_required: true,
    last_checked_at: at,
    schedule: { updates: 'Sundays at 05:00', reboot: '' },
  }
  steppedUp = false
  requests: string[] = []

  answer(request: string): Response {
    const [, id] = /^GET \/api\/v1\/admin\/runs\/(\w+)/.exec(request) ?? []
    if (request.includes('/logs')) return Response.json({ run_id: id, lines: [{ sequence: 1, timestamp: at, level: 'info', message: `Log of ${id}` }] })
    if (id) return Response.json(run(id, '', `run ${id}`))
    switch (request) {
      case 'GET /api/v1/me':
        return Response.json({ ...user, ...(this.steppedUp && { step_up_valid_until: new Date(Date.now() + 299_000).toISOString() }) })
      case 'POST /api/v1/demo/step-up':
        this.steppedUp = true
        return Response.json(user)
      case 'GET /api/v1/admin/backups':
        return Response.json(this.backups)
      case 'GET /api/v1/admin/updates':
        return Response.json(this.updates)
      case 'POST /api/v1/admin/backups/run':
        return Response.json(run('b1', 'backup.run', 'backup'), { status: 202 })
      case 'POST /api/v1/admin/backups/restore-test':
        return Response.json(run('t1', 'backup.restore_test', 'test'), { status: 202 })
      case applied: {
        if (this.steppedUp) return Response.json(run('u1', 'updates.apply', 'updates'), { status: 202 })
        const detail = 'Confirm your identity with your passkey to continue.'
        return Response.json({ title: 'Forbidden', status: 403, detail, code: 'step_up_required', step_up_url: '/api/v1/auth/step-up', window_seconds: 300 }, { status: 403 })
      }
    }
    return Response.json({ detail: 'No data.' }, { status: 503 })
  }

  changes(): string[] {
    return this.requests.filter((request) => !request.startsWith('GET'))
  }
}

let server: Server

beforeEach(() => {
  server = new Server()
  window.history.replaceState(null, '', '/admin/automation')
  vi.stubGlobal(
    'fetch',
    vi.fn((path: string, init?: RequestInit) => {
      const request = `${init?.method ?? 'GET'} ${path}`
      server.requests.push(request)
      return Promise.resolve(server.answer(request))
    }),
  )
})

function open({ query = '', runs = [] as Run[] } = {}) {
  render(
    <AccountContext value={{ user, switchRole: vi.fn(), signOut: vi.fn() }}>
      <LiveContext value={{ ...initialLive, runs: Object.fromEntries(runs.map((item) => [item.id, item])) }}>
        <AutomationPage query={query} />
      </LiveContext>
    </AccountContext>,
  )
}

const card = (name: string) => within(screen.getByRole('region', { name }))
const backups = () => card('Backups & restore verification')
const updates = () => card('Host updates')
const button = (name: string) => screen.getByRole<HTMLButtonElement>('button', { name })

describe('Backups', () => {
  it('shows the repository, the last results, and the snapshots', async () => {
    open()
    expect(await screen.findByText('Healthy')).toBeTruthy()
    expect(backups().getByText('rest:https://backup.example.net/node')).toBeTruthy()
    expect(backups().getByText('Daily at 03:00')).toBeTruthy()
    expect(backups().getByText('Not configured')).toBeTruthy()
    expect(backups().getAllByText('Succeeded')).toHaveLength(2)
    expect(backups().getByText(/1,284 files verified in 41s/)).toBeTruthy()
    expect(backups().getByText('(14 snapshots in total)')).toBeTruthy()
    expect(backups().getByText('2.1 GiB')).toBeTruthy()

    const rows = () => within(screen.getByRole('table', { name: 'Recent snapshots' })).getAllByText(/^\d\dabcdef$/)
    expect(rows()).toHaveLength(10)
    fireEvent.click(button('Show all 12'))
    expect(rows()).toHaveLength(12)
  })

  it('starts a backup, then a restore test, and shows the latest run', async () => {
    open()
    await screen.findByText('Healthy')
    fireEvent.click(button('Run backup'))
    expect(await screen.findByText('Log of b1')).toBeTruthy()
    fireEvent.click(button('Test restore'))
    expect(await screen.findByText('Log of t1')).toBeTruthy()
    expect(screen.queryByText('Log of b1')).toBeNull()
    expect(server.changes()).toEqual(['POST /api/v1/admin/backups/run', 'POST /api/v1/admin/backups/restore-test'])
  })

  it('shows a run that somebody else has started', async () => {
    open({ runs: [run('x1', 'backup.run', 'backup', { status: 'running', finished_at: null })] })
    expect(await screen.findByText('Log of x1')).toBeTruthy()
    expect(button('Backing up…').disabled).toBe(true)
    expect(button('Test restore').disabled).toBe(true)
  })

  it('explains failures', async () => {
    Object.assign(server.backups, {
      status: 'degraded',
      last_backup: { finished_at: at, status: 'failed', snapshot_id: '', message: 'The repository is locked.' },
      last_restore_test: null,
    })
    open()
    expect(await screen.findByText('Needs attention')).toBeTruthy()
    expect(screen.getByText('The repository is locked.')).toBeTruthy()
    expect(screen.getByText(/^Nobody knows yet/)).toBeTruthy()
  })

  it.each<[string, Partial<BackupsStatus>, string]>([
    ['nothing is configured', { status: 'not_configured', snapshots: [], snapshot_count: 0 }, '--restic-repository'],
    ['restic is missing', { status: 'unavailable', message: 'Restic is not installed.', snapshots: [], snapshot_count: 0, observed_at: null }, 'Restic is not installed.'],
  ])('offers no actions if %s', async (_name, state, text) => {
    Object.assign(server.backups, state)
    open()
    expect(await screen.findByText(text)).toBeTruthy()
    expect(button('Run backup').disabled).toBe(true)
    expect(button('Test restore').disabled).toBe(true)
    // Nobody knows whether the repository is empty.
    expect(screen.queryByText(/contains no snapshots/)).toBeNull()
  })
})

describe('Host updates', () => {
  it('shows pending packages, schedules, and the required reboot', async () => {
    open()
    expect(await screen.findByText('Reboot required')).toBeTruthy()
    expect(updates().getByText('3 updates, 2 for security')).toBeTruthy()
    expect(updates().getByText(/does not install 1 more update/)).toBeTruthy()
    expect(updates().getByText('Sundays at 05:00')).toBeTruthy()
    expect(updates().getAllByText('Security')).toHaveLength(2)
    expect(updates().getByText('Regular')).toBeTruthy()
  })

  it('applies updates after a step-up', async () => {
    open()
    await screen.findByText('Step-up required for changes')
    fireEvent.click(button('Apply OS updates'))
    const modal = within(await screen.findByRole('dialog', { name: 'Confirm it’s you' }))
    expect(server.changes()).toEqual([applied])
    fireEvent.click(modal.getByRole('button', { name: 'Simulate passkey' }))
    expect(await screen.findByText('Log of u1')).toBeTruthy()
    expect(server.changes()).toEqual([applied, 'POST /api/v1/demo/step-up', applied])
    expect(await screen.findByText(/^Step-up active/)).toBeTruthy()
  })

  it('does nothing, and reports no failure, if the user cancels the step-up', async () => {
    open()
    await screen.findByText('Step-up required for changes')
    fireEvent.click(button('Apply OS updates'))
    const modal = within(await screen.findByRole('dialog', { name: 'Confirm it’s you' }))
    act(() => modal.getByRole('button', { name: 'Cancel' }).click())
    await waitFor(() => expect(button('Apply OS updates').disabled).toBe(false))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(server.changes()).toEqual([applied])
  })

  it('reports a step-up that failed in the same window, once', async () => {
    window.history.replaceState(null, '', '/admin/automation?step_up=failed')
    open()
    expect(await screen.findByText(/no updates were applied/)).toBeTruthy()
    expect(window.location.search).toBe('')
    // It is no longer true once the user tries again.
    await screen.findByText('Step-up required for changes')
    fireEvent.click(button('Apply OS updates'))
    expect(await screen.findByRole('dialog')).toBeTruthy()
    expect(screen.queryByText(/no updates were applied/)).toBeNull()
  })

  it('claims nothing on a host without apt', async () => {
    server.updates = { ...server.updates, status: 'unavailable', message: 'This host has no apt-get.', updates: [], total_count: 0, last_checked_at: null }
    open()
    expect(await screen.findByText('This host has no apt-get.')).toBeTruthy()
    expect(button('Apply OS updates').disabled).toBe(true)
    expect(screen.queryByText('No updates are pending.')).toBeNull()
    expect(screen.queryByText('Up to date')).toBeNull()
  })
})

it('filters snapshots and packages', async () => {
  open({ query: 'photos' })
  expect(await screen.findByText('03abcdef')).toBeTruthy()
  expect(screen.queryByText('04abcdef')).toBeNull()
  expect(screen.getByText('No package matches the filter.')).toBeTruthy()
})
