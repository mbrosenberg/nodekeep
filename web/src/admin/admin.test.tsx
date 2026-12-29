import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Container, CurrentUser, FieldDiff, GitStatus, Launcher, Run, Stack } from '../api/client'
import { LiveProvider } from '../components/LiveProvider'
import { AccountContext } from '../lib/account'
import AdminShell from './AdminShell'

const sha = 'c4e8a17f0b9d52634e7a8c1f3d6b50927ae4f18d'
const at = '2026-01-02T03:04:05Z'

const launcher: Launcher = {
  groups: [{ id: 'applications', title: 'Applications', tiles: [{ id: 'docs', name: 'Docs', icon: 'docs', url: 'https://docs.home.example.dev/', status: 'stopped', requiresStepUp: false }] }],
}
const user: CurrentUser = {
  id: 'demo-admin',
  displayName: 'Alex',
  roles: ['admin'],
  authentication: { method: 'oidc', passkey: true, authenticatedAt: at, stepUp: { active: false } },
}

function container(name: string, stack: string, values: Partial<Container> = {}): Container {
  return {
    id: name.padEnd(12, '0'),
    name,
    image: `demo/${stack}:1`,
    status: 'Up 2 days',
    state: 'running',
    health: 'healthy',
    memory_bytes: 50,
    memory_limit_bytes: 100,
    cpu_percent: 1,
    created_at: at,
    stack,
    service: 'web',
    group: 'application',
    ...values,
  }
}

function field(name: FieldDiff['field'], live: string[], desired = live): FieldDiff {
  return { field: name, changed: live !== desired, live, desired }
}

class FakeEventSource extends EventTarget {
  static readonly CLOSED = 2
  static latest: FakeEventSource
  readyState = 1
  onerror: (() => void) | null = null
  close = vi.fn()

  constructor() {
    super()
    FakeEventSource.latest = this
  }

  send(name: string, data: unknown) {
    act(() => void this.dispatchEvent(new MessageEvent(name, { data: JSON.stringify(data) })))
  }
}

/** A small host with a drifted stack. Actions change it like the real one. */
class Host {
  requests: string[] = []
  containers: Container[] = [container('docs-web', 'docs', { state: 'restarting' }), container('coredns', 'platform', { group: 'platform' })]
  bodies: unknown[] = []
  applied = false
  runs: Run[] = []
  gitState: GitStatus['sync_state'] = 'synced'
  refusal?: string
  log = ['one']

  git(): GitStatus {
    return {
      repository: 'nodekeep-config',
      branch: 'main',
      commit: { sha, message: 'Update Docs', author: 'Alex', timestamp: at },
      sync_state: this.gitState,
      message: '',
      synced_at: at,
      stack_count: 2,
      drift_count: this.applied ? 0 : 1,
      observed_at: at,
    }
  }

  stacks(): Stack[] {
    const stack = (name: string, drift: Stack['drift'], change_count: number): Stack => ({
      name,
      path: `stacks/${name}/compose.yaml`,
      drift,
      message: '',
      services: ['web'],
      images: [`demo/${name}:2`],
      change_count,
      running_containers: 1,
      total_containers: 1,
    })
    return [stack('docs', this.applied ? 'in_sync' : 'drifted', this.applied ? 0 : 2), stack('notes', 'in_sync', 0)]
  }

  start(kind: string, title: string, target: string, status: Run['status'] = 'running'): Run {
    const run: Run = {
      id: String(this.runs.length + 1),
      kind,
      title,
      target,
      status,
      actor: 'alex@example.com',
      initiator: 'alex@example.com',
      commit_sha: sha,
      started_at: at,
      finished_at: status === 'running' ? null : at,
      summary: '',
    }
    this.runs.unshift(run)
    return run
  }

  finish(id: string, summary: string): Run {
    const run = this.runs.find((candidate) => candidate.id === id)
    if (!run) throw new Error(`no run ${id}`)
    Object.assign(run, { status: 'succeeded', finished_at: at, summary })
    return run
  }

  answer(method: string, path: string, query: URLSearchParams): unknown {
    if (method === 'POST') {
      if (this.refusal) return Response.json({ title: 'Conflict', status: 409, detail: this.refusal }, { status: 409 })
      if (path === '/api/v1/admin/git/sync') return { run_id: this.start('git.sync', 'Sync configuration', 'git', 'succeeded').id, git: this.git() }
      if (path === '/api/v1/admin/stacks/docs/apply') return this.start('stack.apply', 'Apply docs', 'docs')
      if (path.endsWith('/restart')) return this.start('container.restart', 'Restart docs-web', 'docs-web')
    }
    const [, id, logs] = /^\/api\/v1\/admin\/runs\/(\d+)(\/logs)?$/.exec(path) ?? []
    if (logs) {
      const lines = [`Log of ${id}`, ...this.log].map((message, index) => ({ sequence: index + 1, timestamp: at, level: 'info', message }))
      return { run_id: id, lines: lines.slice(Number(query.get('after'))) }
    }
    if (id) return this.runs.find((run) => run.id === id)
    switch (path) {
      case '/api/v1/admin/git':
        return this.git()
      case '/api/v1/admin/stacks':
        return { docker_available: true, commit_sha: sha, stacks: this.stacks(), observed_at: at }
      case '/api/v1/admin/stacks/docs/diff': {
        const fields = this.applied
          ? [field('image', ['demo/docs:2']), field('env_keys', ['TZ'])]
          : [field('image', ['demo/docs:1'], ['demo/docs:2']), field('env_keys', ['TZ'], ['INDEX_PATH', 'TZ'])]
        return { stack: this.stacks()[0], commit_sha: sha, services: [{ service: 'web', state: this.applied ? 'in_sync' : 'drifted', fields }], observed_at: at }
      }
      case '/api/v1/admin/containers':
        return { docker_available: true, containers: this.containers, observed_at: at }
      case '/api/v1/admin/runs':
        return { runs: this.runs.filter((run) => (!query.get('kind') || run.kind === query.get('kind')) && (!query.get('status') || run.status === query.get('status'))) }
      case '/api/v1/admin/audit':
        return { events: [], verified: true }
    }
    if (path.endsWith('/logs')) return { container_id: '', lines: [{ timestamp: at, stream: 'stdout', message: 'INFO  ready' }] }
    return undefined
  }
}

let host: Host

beforeEach(() => {
  host = new Host()
  vi.stubGlobal('EventSource', FakeEventSource)
  vi.stubGlobal(
    'fetch',
    vi.fn((address: string, init?: RequestInit) => {
      const { pathname, search, searchParams } = new URL(address, 'https://node.home.example.dev')
      const method = init?.method ?? 'GET'
      host.requests.push(`${method} ${pathname}${search}`)
      if (typeof init?.body === 'string') host.bodies.push(JSON.parse(init.body))
      const answer = host.answer(method, pathname, searchParams)
      if (answer instanceof Response) return Promise.resolve(answer)
      return Promise.resolve(answer ? Response.json(answer) : Response.json({ detail: 'No data.' }, { status: 503 }))
    }),
  )
})

function open(address: string) {
  window.history.replaceState(null, '', address)
  const path = window.location.pathname
  render(
    <AccountContext value={{ user, launcher, switchRole: vi.fn(), signOut: vi.fn() }}>
      <LiveProvider admin>
        <AdminShell path={path} />
      </LiveProvider>
    </AccountContext>,
  )
}

const region = (name: string) => screen.findByRole('region', { name })

describe('Apps', () => {
  it('reviews and applies a drifted stack', async () => {
    open('/admin/apps')
    const bar = within(await region('Desired state in Git'))
    expect(bar.getByText('c4e8a17')).toBeTruthy()
    expect(bar.getByText('1 drift')).toBeTruthy()

    fireEvent.click(await screen.findByRole('button', { name: 'Review and apply Docs' }))
    const drawer = within(await screen.findByRole('dialog', { name: 'Docs' }))
    const image = (await drawer.findByRole('rowheader', { name: /^Image.*changes/ })).closest('tr')
    expect(image?.textContent).toContain('demo/docs:1demo/docs:2')

    fireEvent.click(drawer.getByRole('button', { name: 'Apply changes' }))
    expect(await drawer.findByText('Log of 1')).toBeTruthy()
    expect(host.bodies).toEqual([{ commit_sha: sha }])
    expect(drawer.getByRole('button', { name: 'Applying…' })).toHaveProperty('disabled', true)

    host.log.push('two')
    FakeEventSource.latest.send('run.updated', { ...host.runs[0] })
    expect(await drawer.findByText('two')).toBeTruthy()
    expect(drawer.getAllByText('Log of 1')).toHaveLength(1)
    expect(host.requests.filter((request) => request.includes('/logs'))).toEqual([
      'GET /api/v1/admin/runs/1/logs?after=0',
      'GET /api/v1/admin/runs/1/logs?after=2',
    ])

    host.applied = true
    FakeEventSource.latest.send('run.updated', host.finish('1', 'In sync with c4e8a17'))
    FakeEventSource.latest.send('git.status', host.git())
    expect(await drawer.findByText('In sync with c4e8a17')).toBeTruthy()
    expect(await drawer.findByRole('button', { name: 'Apply again' })).toHaveProperty('disabled', false)
    expect(drawer.queryByRole('rowheader', { name: /changes/ })).toBeNull()
    expect(bar.getByText('No drift')).toBeTruthy()
    expect(await screen.findByRole('button', { name: 'Review Docs' })).toBeTruthy()
  })

  it('opens the review that the address names', async () => {
    open('/admin/apps?stack=docs')
    const drawer = within(await screen.findByRole('dialog', { name: 'Docs' }))
    expect(await drawer.findByRole('button', { name: 'Apply changes' })).toBeTruthy()
    fireEvent.click(drawer.getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(window.location.search).toBe('')
    fireEvent.click(screen.getByRole('button', { name: 'Review and apply Docs' }))
    expect(window.location.search).toBe('?stack=docs')
  })

  it.each(['nothing', '../runs'])('opens nothing for a stack that is not in the repository: %s', async (name) => {
    open(`/admin/apps?stack=${encodeURIComponent(name)}`)
    expect(await screen.findByText(`The repository contains no stack with the name “${name}”.`)).toBeTruthy()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(host.requests.some((request) => request.includes('/diff'))).toBe(false)
  })

  it('explains why no container has memory statistics', async () => {
    const text = /^Docker reports no memory use/
    host.containers = [container('one', 'docs', { memory_bytes: null }), container('two', 'docs', { memory_bytes: null })]
    open('/admin/apps')
    expect(await screen.findByText(text)).toBeTruthy()
    // One container with a value shows that the statistics work, and stopped ones have none.
    FakeEventSource.latest.send('containers.status', { docker_available: true, containers: [container('one', 'docs'), container('two', 'docs', { memory_bytes: null })], observed_at: at })
    expect(screen.queryByText(text)).toBeNull()
    FakeEventSource.latest.send('containers.status', { docker_available: true, containers: [container('one', 'docs', { state: 'exited', memory_bytes: null })], observed_at: at })
    expect(screen.queryByText(text)).toBeNull()
  })

  it('explains why a stack cannot be applied', async () => {
    host.refusal = 'The configuration has moved. Review the changes again.'
    open('/admin/apps')
    fireEvent.click(await screen.findByRole('button', { name: 'Review and apply Docs' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Apply changes' }))
    expect(await screen.findByText(host.refusal)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Apply changes' })).toHaveProperty('disabled', false)
  })

  it('syncs the repository and shows the result', async () => {
    open('/admin/apps')
    fireEvent.click(await screen.findByRole('button', { name: 'Sync Git' }))
    fireEvent.click(await screen.findByRole('button', { name: 'View run #1' }))
    expect(within(await screen.findByRole('dialog')).getByText('Git sync')).toBeTruthy()
  })

  it('restarts a container and shows its logs', async () => {
    open('/admin/apps')
    fireEvent.click(await screen.findByRole('button', { name: 'Restart docs-web' }))
    const drawer = within(await screen.findByRole('dialog', { name: 'docs-web' }))
    expect(await drawer.findByText('Restart docs-web')).toBeTruthy()
    expect(await drawer.findByText('ready')).toBeTruthy()
    expect(host.requests).toContain('POST /api/v1/admin/containers/docs-web0000/restart')
    FakeEventSource.latest.send('run.updated', host.finish('1', 'Restarted docs-web'))
    expect(await drawer.findByRole('button', { name: 'Restart container' })).toHaveProperty('disabled', false)
    fireEvent.click(drawer.getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('notices that a restart has ended while the stream was interrupted', async () => {
    open('/admin/apps')
    fireEvent.click(await screen.findByRole('button', { name: 'Restart docs-web' }))
    const drawer = within(await screen.findByRole('dialog', { name: 'docs-web' }))
    await drawer.findByText('Log of 1')
    fireEvent.click(drawer.getByRole('button', { name: 'Close' }))
    expect(screen.getByRole('button', { name: 'Restart docs-web' })).toHaveProperty('disabled', true)
    act(() => FakeEventSource.latest.onerror?.())
    host.finish('1', 'Restarted docs-web')
    FakeEventSource.latest.send('connected', { roles: ['admin'] })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Restart docs-web' })).toHaveProperty('disabled', false))
  })

  it('shows a job that has started before the page was opened', async () => {
    host.start('backup.run', 'Back up the host', 'backups', 'succeeded')
    host.start('security.scan', 'Scan images for vulnerabilities', 'images')
    open('/admin/security')
    FakeEventSource.latest.send('connected', { roles: ['admin'] })
    // It may take minutes until there is news about it.
    expect(await screen.findByRole('button', { name: 'Scanning…' })).toHaveProperty('disabled', true)
    expect(await screen.findByText('Log of 2')).toBeTruthy()
  })

  it('filters stacks by drift', async () => {
    open('/admin/apps')
    const stacks = within(await region('Stacks'))
    fireEvent.click(await stacks.findByRole('button', { name: 'Drifted 1' }))
    expect(stacks.getAllByRole('listitem')).toHaveLength(1)
    fireEvent.click(stacks.getByRole('button', { name: 'Missing 0' }))
    expect(stacks.getByText('Nothing matches the filter.')).toBeTruthy()
  })

  it('shows containers without a repository', async () => {
    host.gitState = 'not_configured'
    open('/admin/apps')
    expect(await region('Containers')).toBeTruthy()
    expect(await screen.findByText(/No configuration repository is set up/)).toBeTruthy()
    expect(screen.queryByRole('region', { name: 'Stacks' })).toBeNull()
  })
})

describe('Navigation', () => {
  it.each([
    ['/admin/activity', 'page'],
    ['/admin/host', null],
  ])('offers the activity in the header of small screens: %s', (path, current) => {
    open(path)
    const link = screen.getAllByRole('link', { name: 'Activity' }).find((element) => element.closest('header'))
    expect(link?.getAttribute('href')).toBe('/admin/activity')
    expect(link?.getAttribute('aria-current')).toBe(current)
    expect(link?.className).toContain('touch-target min-w-[40px]')
  })

  it('names what the filter of the host covers', () => {
    open('/admin/host')
    expect(screen.getByPlaceholderText('Filter controls, runs, and audit events…')).toBeTruthy()
  })
})

describe('Activity', () => {
  it('filters runs and shows the details of one', async () => {
    host.start('git.sync', 'Sync configuration', 'git', 'failed')
    host.start('stack.apply', 'Apply docs', 'docs', 'succeeded')
    open('/admin/activity')
    const runs = within(await region('Runs'))
    await waitFor(() => expect(runs.getAllByRole('listitem')).toHaveLength(2))
    fireEvent.change(runs.getByRole('combobox', { name: 'Kind of run' }), { target: { value: 'git.sync' } })
    fireEvent.change(runs.getByRole('combobox', { name: 'Status of run' }), { target: { value: 'failed' } })
    await waitFor(() => expect(runs.getAllByRole('listitem')).toHaveLength(1))
    expect(host.requests).toContain('GET /api/v1/admin/runs?limit=100&kind=git.sync&status=failed')

    fireEvent.click(runs.getByRole('button', { name: /Sync configuration/ }))
    const drawer = within(await screen.findByRole('dialog', { name: 'Sync configuration' }))
    expect(await drawer.findByText('Log of 1')).toBeTruthy()
    expect(drawer.getByText('alex@example.com')).toBeTruthy()
    expect(drawer.getByText('c4e8a17')).toBeTruthy()
  })
})

describe('Platform', () => {
  it('shows the repository', async () => {
    open('/admin/platform')
    const card = within(await region('Configuration repository'))
    expect(await card.findByText(sha)).toBeTruthy()
    expect(card.getByText('Update Docs')).toBeTruthy()
    expect(await screen.findByText('2 in the repository')).toBeTruthy()
  })

  it('shows the services of the platform next to it', async () => {
    open('/admin/platform')
    const card = within(await region('Platform stack'))
    expect(await card.findByText('1 of 5 running')).toBeTruthy()
    expect(card.getAllByRole('listitem').map((item) => item.querySelector('b')?.textContent)).toEqual(['Traefik', 'CoreDNS', 'Pocket ID', 'OpenBao', 'Nodekeep'])
    expect(card.getByText('Running')).toBeTruthy()
    expect(card.getAllByText('Not found')).toHaveLength(4)
    // Applications belong to another card.
    expect(card.queryByText(/docs/)).toBeNull()
  })

  it('links to the web interfaces of the services', async () => {
    launcher.adminLinks = { openbao: 'https://openbao.home.example.dev/', nodekeep: 'https://nodekeep.home.example.dev/', other: 'https://other.home.example.dev/' }
    open('/admin/platform')
    const card = within(await region('Platform stack'))
    const link = await card.findByRole('link', { name: /^OpenBao/ })
    delete launcher.adminLinks
    expect(link.getAttribute('href')).toBe('https://openbao.home.example.dev/')
    expect(link.getAttribute('target')).toBe('_blank')
    expect(link.getAttribute('rel')).toBe('noopener noreferrer')
    expect(card.getByRole('link', { name: /^Nodekeep/ }).getAttribute('href')).toBe('https://nodekeep.home.example.dev/')
    expect(card.getAllByRole('link')).toHaveLength(2)
  })

  it('links from each stack to its review', async () => {
    open('/admin/platform')
    const card = within(await region('Managed stacks'))
    const link = await card.findByRole('link', { name: /^docs/ })
    expect(link.getAttribute('href')).toBe('/admin/apps?stack=docs')
    fireEvent.click(link)
    expect(window.location.pathname + window.location.search).toBe('/admin/apps?stack=docs')
  })
})
