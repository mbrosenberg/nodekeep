import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Container, CurrentUser, FieldDiff, GitStatus, ImageUpdate, Launcher, Run, Stack } from '../api/client'
import { LiveProvider } from '../components/LiveProvider'
import { AccountContext } from '../lib/account'
import { usePath } from '../lib/router'
import AdminShell from './AdminShell'
import { at, container, FakeEventSource, finding, hardening, imageUpdate, posture, scanned, sha } from './testServer'


const launcher: Launcher = {
  groups: [
    {
      id: 'applications',
      title: 'Applications',
      tiles: [
        { id: 'docs', name: 'Docs', icon: 'docs', url: 'https://docs.example.net/', status: 'stopped', requiresStepUp: false },
        { id: 'photos', name: 'Photos', icon: 'photos', url: 'https://photos.example.net/', status: 'running', requiresStepUp: false },
      ],
    },
  ],
  instance: { baseDomain: 'example.net', version: 'v0.4.0', hostname: 'node.example.net' },
}
const user: CurrentUser = {
  id: 'demo-admin',
  displayName: 'Alex',
  roles: ['admin'],
  authentication: { method: 'oidc', passkey: true, authenticatedAt: at, stepUp: { active: false } },
}

function field(name: FieldDiff['field'], live: string[], desired = live): FieldDiff {
  return { field: name, changed: live !== desired, live, desired }
}

const docs = container('docs-web', 'docs', { image: 'demo/docs:1.8.0', state: 'restarting' })
const photosWeb = container('photos-web', 'photos', { image: 'demo/photos:2.4.1' })
const photosWorker = container('photos-worker', 'photos', { image: 'demo/photos:2.4.1', service: 'worker' })
const coredns = container('coredns', 'coredns', { image: 'demo/coredns:1.14.2', group: 'platform', scope: 'platform', role: 'dns' })
const findings = [finding(1, 'high'), finding(2, 'medium', { fixed_version: '' })]

/** A small host with a drifted stack. Actions change it like the real one. */
class Host {
  requests: string[] = []
  containers: Container[] = [docs, photosWeb, photosWorker, coredns]
  bodies: unknown[] = []
  applied = false
  runs: Run[] = []
  gitState: GitStatus['sync_state'] = 'synced'
  refusal?: string
  log = ['one']
  imageUpdates: ImageUpdate[] = [imageUpdate('photos', '2.4.1', '2.5.0', { container_names: ['photos-web'] })]

  git(): GitStatus {
    return {
      repository: 'nodekeep-config',
      branch: 'main',
      commit: { sha, message: 'Update Docs', author: 'Alex', timestamp: at },
      sync_state: this.gitState,
      message: '',
      synced_at: at,
      stack_count: 3,
      drift_count: this.applied ? 0 : 1,
      observed_at: at,
    }
  }

  stacks(): Stack[] {
    const stack = (name: string, drift: Stack['drift'], change_count: number, values: Partial<Stack> = {}): Stack => ({
      name,
      path: `stacks/${name}/compose.yaml`,
      drift,
      message: '',
      services: ['web'],
      images: [`demo/${name}:2`],
      change_count,
      running_containers: 1,
      total_containers: 1,
      scope: 'app',
      role: 'app',
      ...values,
    })
    return [
      stack('coredns', 'in_sync', 0, { scope: 'platform', role: 'dns' }),
      stack('docs', this.applied ? 'in_sync' : 'drifted', this.applied ? 0 : 2),
      stack('notes', 'missing', 1),
      stack('photos', 'in_sync', 0),
    ]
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
      if (path === '/api/v1/admin/stacks/docs/apply') return this.start('stack.apply', 'Apply docs', 'docs')
      if (path.endsWith('/restart')) return this.start('container.restart', 'Restart docs-web', 'docs-web')
      if (path === '/api/v1/admin/posture/scan') return this.start('security.scan', 'Scan images for vulnerabilities', 'images')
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
        return { stack: this.stacks()[1], commit_sha: sha, services: [{ service: 'web', state: this.applied ? 'in_sync' : 'drifted', fields }], observed_at: at }
      }
      case '/api/v1/admin/containers':
        return { docker_available: true, containers: this.containers, observed_at: at }
      case '/api/v1/admin/posture':
        return posture(findings, [scanned('demo/photos:2.4.1', findings, { container_names: ['photos-web', 'photos-worker'], stack_name: 'photos' }), scanned('demo/docs:1.8.0', findings, { container_names: ['docs-web'], stack_name: 'docs' })])
      case '/api/v1/admin/image-updates':
        return { enabled: true, docker_available: true, updates: this.imageUpdates, observed_at: at }
      case '/api/v1/admin/hardening':
        return { docker_available: true, containers: [hardening(photosWeb), hardening(photosWorker, { memory_limit_set: 'finding' })], observed_at: at }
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
  vi.stubGlobal('scrollTo', vi.fn())
  vi.stubGlobal(
    'fetch',
    vi.fn((address: string, init?: RequestInit) => {
      const { pathname, search, searchParams } = new URL(address, 'https://node.example.net')
      const method = init?.method ?? 'GET'
      host.requests.push(`${method} ${pathname}${search}`)
      if (typeof init?.body === 'string') host.bodies.push(JSON.parse(init.body))
      const answer = host.answer(method, pathname, searchParams)
      if (answer instanceof Response) return Promise.resolve(answer)
      return Promise.resolve(answer ? Response.json(answer) : Response.json({ detail: 'No data.' }, { status: 503 }))
    }),
  )
})

/** The administration area at the address of the page, which it follows like the application does. */
function Shell() {
  const path = usePath()
  return (
    <AccountContext value={{ user, launcher, switchRole: vi.fn(), signOut: vi.fn() }}>
      <LiveProvider admin>
        <AdminShell path={path} />
      </LiveProvider>
    </AccountContext>
  )
}

function open(address: string) {
  window.history.replaceState(null, '', address)
  render(<Shell />)
}

const address = () => window.location.pathname + window.location.search
const region = (name: string) => screen.findByRole('region', { name })
const [sidebar, bottomBar] = [0, 1] as const
const admin = (which: 0 | 1) => within(screen.getAllByRole('navigation', { name: 'Admin' })[which] as HTMLElement)
const names = (links: HTMLElement[]) => links.map((link) => link.textContent)

describe('Navigation', () => {
  it('has one entry for all apps, Security at the top, and the views of the platform below', () => {
    open('/admin/apps')
    const nav = admin(sidebar)
    expect(names(nav.getAllByRole('link'))).toEqual(['Apps', 'Security', 'Host', 'Containers', 'Firewall', 'Backups', 'Secrets', 'Activity', 'Settings', 'Launcher'])
    expect(names(within(nav.getByRole('list', { name: 'Platform' })).getAllByRole('link'))).toEqual(['Host', 'Containers', 'Firewall', 'Backups', 'Secrets'])
    // Neither an overview nor an entry for each application.
    expect(nav.queryByRole('link', { name: /Overview|Docs|Photos/ })).toBeNull()
    expect(nav.getAllByRole('link').map((link) => link.getAttribute('href'))).toEqual([
      '/admin/apps',
      '/admin/security',
      '/admin/platform/host',
      '/admin/platform/containers',
      '/admin/platform/firewall',
      '/admin/backups',
      '/admin/secrets',
      '/admin/activity',
      '/admin/settings',
      '/',
    ])
  })

  it.each([
    ['/admin/apps', 'Apps', 'Apps'],
    ['/admin/security', 'Security', 'Security'],
    ['/admin/platform/host', 'Host', 'Host'],
    ['/admin/platform/containers', 'Platform containers', 'Containers'],
    ['/admin/platform/firewall', 'Firewall', 'Firewall'],
    ['/admin/backups', 'Backups', 'Backups'],
    ['/admin/secrets', 'Secrets', 'Secrets'],
    ['/admin/activity', 'Activity', 'Activity'],
    ['/admin/settings', 'Settings', 'Settings'],
  ])('shows the view at %s', (path, heading, entry) => {
    open(path)
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe(heading)
    const current = admin(sidebar).getAllByRole('link').filter((link) => link.getAttribute('aria-current') === 'page')
    expect(names(current)).toEqual([entry])
    expect(address()).toBe(path)
  })

  it.each([
    ['/admin', '/admin/apps'],
    ['/admin/host', '/admin/platform/host'],
    ['/admin/host?step_up=failed', '/admin/platform/host'],
    ['/admin/platform', '/admin/platform/host'],
    ['/admin/containers', '/admin/platform/containers'],
    ['/admin/firewall', '/admin/platform/firewall'],
    ['/admin/automation', '/admin/backups'],
    ['/admin/platform/backups', '/admin/backups'],
    ['/admin/platform/secrets', '/admin/secrets'],
    ['/admin/security?tab=secrets', '/admin/secrets'],
    ['/admin/overview', '/admin/apps'],
    ['/admin/apps/docs', '/admin/apps'],
  ])('leads from %s to %s', async (from, to) => {
    open(from)
    // The page reports a failed step-up once, and removes it from the address.
    await waitFor(() => expect(address()).toBe(to))
    expect(screen.getByRole('heading', { level: 1 })).toBeTruthy()
  })

  it('keeps the parameters of an address that has moved', async () => {
    open('/admin/containers?cves=coredns')
    await waitFor(() => expect(address()).toBe('/admin/platform/containers?cves=coredns'))
    expect(await screen.findByRole('dialog', { name: 'CVEs of coredns' })).toBeTruthy()
  })

  it('offers five entries at the bottom of small screens, with one for the whole platform', () => {
    open('/admin/platform/firewall')
    const bar = admin(bottomBar)
    expect(names(bar.getAllByRole('link'))).toEqual(['Apps', 'Security', 'Platform', 'Activity', 'Settings'])
    const platform = bar.getByRole('link', { name: 'Platform' })
    expect(platform.getAttribute('href')).toBe('/admin/platform/host')
    expect(platform.getAttribute('aria-current')).toBe('page')
    expect(bar.getByRole('link', { name: 'Apps' }).getAttribute('aria-current')).toBeNull()
    // Large enough for a finger.
    for (const link of bar.getAllByRole('link')) expect(link.className).toContain('min-h-[50px]')
  })

  it('offers the views of the platform in a row of their own on small screens', () => {
    open('/admin/secrets')
    const pills = within(screen.getByRole('navigation', { name: 'Platform' }))
    expect(names(pills.getAllByRole('link'))).toEqual(['Host', 'Containers', 'Firewall', 'Backups', 'Secrets'])
    expect(pills.getByRole('link', { name: 'Secrets' }).getAttribute('aria-current')).toBe('page')
    expect(screen.getByRole('navigation', { name: 'Platform' }).className).toContain('scroll-row')
    for (const link of pills.getAllByRole('link')) expect(link.className).toContain('min-h-[44px]')
    fireEvent.click(pills.getByRole('link', { name: 'Backups' }))
    expect(address()).toBe('/admin/backups')
  })

  it.each(['/admin/apps', '/admin/security', '/admin/activity', '/admin/settings'])('has no such row at %s', (path) => {
    open(path)
    expect(screen.queryByRole('navigation', { name: 'Platform' })).toBeNull()
  })

  it('shows everywhere that a run is in progress', async () => {
    host.start('backup.run', 'Back up the host', 'backups')
    open('/admin/apps')
    FakeEventSource.latest.send('connected', { roles: ['admin'] })
    expect(await admin(sidebar).findByText('A run is in progress')).toBeTruthy()
    expect(admin(bottomBar).getByText('A run is in progress')).toBeTruthy()
    FakeEventSource.latest.send('run.updated', host.finish('1', 'Backed up 1284 files'))
    expect(screen.queryByText('A run is in progress')).toBeNull()
  })
})

describe('Apps', () => {
  it('shows each application with its containers, and nothing of the platform', async () => {
    open('/admin/apps')
    const photos = within(await region('Photos'))
    expect(photos.getByText('photos.example.net')).toBeTruthy()
    expect(photos.getByRole('link', { name: 'Open Photos (opens in a new tab)' }).getAttribute('href')).toBe('https://photos.example.net/')
    const rows = within(photos.getByRole('list', { name: 'Containers of Photos' }))
    expect(Array.from(photos.getByRole('list', { name: 'Containers of Photos' }).children).map((item) => item.getAttribute('aria-label'))).toEqual(['photos-web', 'photos-worker'])

    const web = within(rows.getByRole('listitem', { name: 'photos-web' }))
    expect(web.getByText('demo/photos:2.4.1')).toBeTruthy()
    // The tag in use and the newer one, with the action that leads there.
    expect(await web.findByText('2.5.0')).toBeTruthy()
    expect(web.getByRole('button', { name: 'Update image of photos-web to 2.5.0' })).toBeTruthy()
    expect(await web.findByRole('button', { name: 'View CVEs of photos-web: 1 High · 1 fixable' })).toBeTruthy()
    expect(web.getByText(/^Scanned/)).toBeTruthy()
    expect(web.getByRole('button', { name: 'Scan image of photos-web' })).toBeTruthy()
    expect(await web.findByRole('button', { name: 'Runtime hardening — 9/9 passed' })).toBeTruthy()
    expect(within(rows.getByRole('listitem', { name: 'photos-worker' })).getByRole('button', { name: 'Runtime hardening — 8/9 passed · 1 to fix' })).toBeTruthy()

    // A stack of the repository that has no containers yet is an application too.
    expect(within(await region('notes')).getByText(/It has no containers on this host/)).toBeTruthy()
    expect(within(await region('Docs')).getByText('Restarting')).toBeTruthy()
    expect(screen.queryByRole('region', { name: 'coredns' })).toBeNull()
    expect(screen.queryByText('coredns')).toBeNull()
  })

  it('filters the applications by what can be done about them', async () => {
    open('/admin/apps')
    await region('Photos')
    const filter = within(screen.getByRole('group', { name: 'Filter apps' }))
    await waitFor(() => expect(filter.getAllByRole('button').map((button) => button.textContent)).toEqual(['All 3', 'Update available 1', 'Open findings 1', 'Not in sync 2']))
    const apps = () => within(screen.getByRole('main')).getAllByRole('heading', { level: 2 }).map((heading) => heading.textContent)
    expect(apps()).toEqual(['Docs', 'notes', 'Photos'])
    fireEvent.click(filter.getByRole('button', { name: 'Update available 1' }))
    expect(apps()).toEqual(['Photos'])
    fireEvent.click(filter.getByRole('button', { name: 'Not in sync 2' }))
    expect(apps()).toEqual(['Docs', 'notes'])
    fireEvent.change(screen.getByRole('searchbox', { name: 'Filter' }), { target: { value: 'docs-web' } })
    expect(apps()).toEqual(['Docs'])
    fireEvent.change(screen.getByRole('searchbox', { name: 'Filter' }), { target: { value: 'photos' } })
    expect(screen.getByText('Nothing matches the filter.')).toBeTruthy()
  })

  it('reviews and applies a drifted stack', async () => {
    open('/admin/apps')
    expect(within(await region('Docs')).getByText('Drifted')).toBeTruthy()
    fireEvent.click(await screen.findByRole('button', { name: 'Review and apply Docs' }))
    const drawer = within(await screen.findByRole('dialog', { name: 'Docs' }))
    const image = (await drawer.findByRole('rowheader', { name: /^Image.*changes/ })).closest('tr')
    expect(image?.textContent).toContain('demo/docs:1demo/docs:2')

    fireEvent.click(drawer.getByRole('button', { name: 'Apply changes' }))
    expect(await drawer.findByText('Log of 1')).toBeTruthy()
    expect(host.bodies).toEqual([{ commit_sha: sha }])
    expect(drawer.getByRole('button', { name: 'Applying…' })).toHaveProperty('disabled', true)
    expect(drawer.getByRole('region', { name: 'Run progress' }).dataset.status).toBe('running')
    expect(drawer.getByRole('timer', { name: 'Elapsed' })).toBeTruthy()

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
    expect(drawer.getByRole('region', { name: 'Run progress' }).dataset.status).toBe('succeeded')
    expect(await drawer.findByRole('button', { name: 'Apply again' })).toHaveProperty('disabled', false)
    expect(drawer.queryByRole('rowheader', { name: /changes/ })).toBeNull()
    expect(await screen.findByRole('button', { name: 'Review Docs' })).toBeTruthy()
    expect(within(await region('Docs')).queryByText('Drifted')).toBeNull()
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

  it('leads to the platform for the review of one of its stacks', async () => {
    open('/admin/apps?stack=coredns')
    await waitFor(() => expect(address()).toBe('/admin/platform/containers?stack=coredns'))
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Platform containers')
  })

  it('explains why a stack cannot be applied', async () => {
    host.refusal = 'The configuration has moved. Review the changes again.'
    open('/admin/apps')
    fireEvent.click(await screen.findByRole('button', { name: 'Review and apply Docs' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Apply changes' }))
    expect(await screen.findByText(host.refusal)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Apply changes' })).toHaveProperty('disabled', false)
  })

  it('scans the images of one application, and tells how far the scan is', async () => {
    open('/admin/apps')
    const photos = within(await region('Photos'))
    fireEvent.click(await photos.findByRole('button', { name: 'Scan Photos' }))
    const status = await photos.findByRole('status', { name: 'Scan of Photos' })
    await waitFor(() => expect(status.dataset.phase).toBe('scanning'))
    expect(host.bodies).toEqual([{ stack: 'photos' }])
    expect(photos.getByRole('button', { name: 'Scan Photos' }).textContent).toBe('Scanning…')
    // The host scans one selection at a time.
    expect(photos.getByRole<HTMLButtonElement>('button', { name: 'Scan image of photos-web' }).disabled).toBe(true)
    FakeEventSource.latest.send('run.updated', host.finish('1', 'Found 2 vulnerabilities in 1 image'))
    await waitFor(() => expect(status.dataset.phase).toBe('done'))
    expect(within(status).getByText('Found 2 vulnerabilities in 1 image')).toBeTruthy()
    expect(photos.getByRole<HTMLButtonElement>('button', { name: 'Scan image of photos-web' }).disabled).toBe(false)
  })

  it('lists the CVEs of a container in a drawer, with what to do about them', async () => {
    open('/admin/apps')
    fireEvent.click(await screen.findByRole('button', { name: 'View CVEs of photos-web: 1 High · 1 fixable' }))
    expect(address()).toBe('/admin/apps?cves=photos-web')
    const drawer = within(await screen.findByRole('dialog', { name: 'CVEs of photos-web' }))
    expect(drawer.getByText('demo/photos:2.4.1')).toBeTruthy()
    const items = () => drawer.getAllByRole('listitem').map((item) => item.getAttribute('aria-label'))
    expect(items()).toEqual(['CVE-2099-0001', 'CVE-2099-0002'])
    const [first, second] = drawer.getAllByRole('listitem')
    expect(within(first as HTMLElement).getByText('High')).toBeTruthy()
    expect(within(first as HTMLElement).getByText('Fixable')).toBeTruthy()
    expect(first?.textContent).toContain('libimage2.4.0 →fixed in 2.4.1')
    expect(within(second as HTMLElement).getByText('No fix yet')).toBeTruthy()
    expect(within(second as HTMLElement).getByText('no fix yet')).toBeTruthy()

    const filter = within(drawer.getByRole('group', { name: 'Filter by fix' }))
    expect(filter.getAllByRole('button').map((button) => button.textContent)).toEqual(['All 2', 'Fixable 1', 'Unfixable 1', 'Waived 0'])
    fireEvent.click(filter.getByRole('button', { name: 'Unfixable 1' }))
    expect(items()).toEqual(['CVE-2099-0002'])
    fireEvent.click(filter.getByRole('button', { name: 'Waived 0' }))
    expect(drawer.getByText('Nothing matches the filter.')).toBeTruthy()

    fireEvent.click(drawer.getByRole('button', { name: 'Rescan image' }))
    expect(await drawer.findByRole('status', { name: 'Scan of photos-web' })).toBeTruthy()
    expect(host.bodies).toEqual([{ container: 'photos-web' }])
    expect(drawer.getByRole('button', { name: 'Update image to 2.5.0' })).toBeTruthy()
  })

  it('leaves the list of CVEs for the review of the newer image', async () => {
    open('/admin/apps?cves=photos-web')
    const drawer = within(await screen.findByRole('dialog', { name: 'CVEs of photos-web' }))
    fireEvent.click(await drawer.findByRole('button', { name: 'Update image to 2.5.0' }))
    expect(await screen.findByRole('dialog', { name: 'Update image of photos-web' })).toBeTruthy()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect(window.location.search).toBe('')
  })

  it('says what is known about an image that was never scanned', async () => {
    open('/admin/apps?cves=photos-worker')
    host.imageUpdates = []
    const drawer = within(await screen.findByRole('dialog', { name: 'CVEs of photos-worker' }))
    expect(await drawer.findAllByRole('listitem')).toHaveLength(2)
    expect(drawer.queryByRole('button', { name: /^Update image/ })).toBeNull()
    expect(drawer.getByText(/No newer image is known/)).toBeTruthy()
  })

  it('shows the logs of a container, and restarts it from there', async () => {
    open('/admin/apps')
    fireEvent.click(await screen.findByRole('button', { name: 'Logs of docs-web' }))
    const drawer = within(await screen.findByRole('dialog', { name: 'docs-web' }))
    expect(await drawer.findByText('ready')).toBeTruthy()
    expect(drawer.getByText('50 MiB of 100 MiB'.replace('50 MiB', '0 MiB').replace('100 MiB', '0 MiB'))).toBeTruthy()
    fireEvent.click(drawer.getByRole('button', { name: 'Restart container' }))
    expect(await drawer.findByText('Restart docs-web')).toBeTruthy()
    expect(host.requests).toContain('POST /api/v1/admin/containers/docs-web0000/restart')
    expect(drawer.getByRole('button', { name: 'Restarting…' })).toHaveProperty('disabled', true)
    FakeEventSource.latest.send('run.updated', host.finish('1', 'Restarted docs-web'))
    expect(await drawer.findByRole('button', { name: 'Restart container' })).toHaveProperty('disabled', false)
    fireEvent.click(drawer.getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('explains in the details why a container has no memory statistics', async () => {
    host.containers = [container('one', 'docs', { memory_bytes: null })]
    open('/admin/apps')
    fireEvent.click(await screen.findByRole('button', { name: 'Logs of one' }))
    expect(await screen.findByText(/^Docker reports no memory use/)).toBeTruthy()
  })

  it('says that an application is not in the repository only once the stacks are known', async () => {
    host.containers = [...host.containers, container('adhoc', '', { image: 'demo/adhoc:1' })]
    open('/admin/apps')
    expect(within(await region('adhoc')).getByText('Not in the configuration repository')).toBeTruthy()
  })

  it('does not guess what the repository contains while the stacks cannot be loaded', async () => {
    host.containers = [...host.containers, container('adhoc', '', { image: 'demo/adhoc:1' })]
    const answer = host.answer.bind(host)
    host.answer = (method, path, query) => (path === '/api/v1/admin/stacks' ? undefined : answer(method, path, query))
    open('/admin/apps')
    expect(await screen.findByText('No data.')).toBeTruthy()
    expect(await region('adhoc')).toBeTruthy()
    expect(screen.queryByText('Not in the configuration repository')).toBeNull()
  })

  it('reports a step-up that failed in the same window, until the user tries again', async () => {
    open('/admin/apps?step_up=failed')
    expect(await screen.findByText('Your identity was not confirmed, so nothing was changed.')).toBeTruthy()
    expect(window.location.search).toBe('')
    fireEvent.click(await screen.findByRole('button', { name: 'Update image of photos-web to 2.5.0' }))
    expect(await screen.findByRole('dialog', { name: 'Update image of photos-web' })).toBeTruthy()
    expect(screen.queryByText(/was not confirmed/)).toBeNull()
  })

  it('shows containers without a repository', async () => {
    host.gitState = 'not_configured'
    open('/admin/apps')
    expect(await screen.findByText(/No configuration repository is set up/)).toBeTruthy()
    const photos = within(await region('Photos'))
    expect(photos.getByRole('listitem', { name: 'photos-web' })).toBeTruthy()
    expect(photos.queryByRole('button', { name: /^Review/ })).toBeNull()
    expect(screen.queryByRole('region', { name: 'notes' })).toBeNull()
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

  it('filters runs by the part of the server that they belong to, and by text', async () => {
    host.start('git.sync', 'Sync configuration', 'git', 'succeeded')
    host.start('stack.apply', 'Apply docs', 'docs', 'succeeded')
    host.start('security.scan', 'Scan images for vulnerabilities', 'images', 'succeeded')
    host.start('firewall.apply', 'Apply firewall rules', 'firewall', 'failed')
    open('/admin/activity')
    const runs = within(await region('Runs'))
    const titles = () => runs.queryAllByRole('listitem').map((item) => item.querySelector('button')?.textContent)
    await waitFor(() => expect(titles()).toHaveLength(4))
    const areas = within(screen.getByRole('group', { name: 'Filter runs by area' }))
    fireEvent.click(areas.getByRole('button', { name: 'Apps' }))
    expect(titles()).toEqual(['Apply docs #2'])
    fireEvent.click(areas.getByRole('button', { name: 'Security' }))
    expect(titles()).toEqual(['Scan images for vulnerabilities #3'])
    fireEvent.click(areas.getByRole('button', { name: 'Platform' }))
    expect(titles()).toEqual(['Apply firewall rules #4', 'Sync configuration #1'])
    fireEvent.change(screen.getByRole('searchbox', { name: 'Filter' }), { target: { value: 'FIREWALL' } })
    expect(titles()).toEqual(['Apply firewall rules #4'])
    fireEvent.click(areas.getByRole('button', { name: 'Apps' }))
    expect(runs.getByText('Nothing matches the filter.')).toBeTruthy()
  })

  it('shows what runs right now with its clock, and how it ends', async () => {
    host.start('stack.apply', 'Apply docs', 'docs', 'succeeded')
    // It has started before the page was opened.
    host.start('backup.run', 'Back up the host', 'backups')
    open('/admin/activity')
    const live = within(await region('Live'))
    expect(live.getByText('1 in progress')).toBeTruthy()
    const progress = await live.findByRole('region', { name: 'Run progress' })
    await waitFor(() => expect(progress.dataset.status).toBe('running'))
    expect(within(progress).getByText('Running')).toBeTruthy()
    expect(within(progress).getByRole('timer', { name: 'Elapsed' })).toBeTruthy()
    expect(within(progress).getByRole('progressbar', { name: 'Back up the host in progress' })).toBeTruthy()
    // The log is there for whoever asks for it.
    expect(within(progress).queryByRole('log')).toBeNull()
    fireEvent.click(within(progress).getByRole('button', { name: 'Show log' }))
    expect(await within(progress).findByText('Log of 2')).toBeTruthy()

    fireEvent.click(within(screen.getByRole('group', { name: 'Filter runs by area' })).getByRole('button', { name: 'Security' }))
    expect(screen.queryByRole('region', { name: 'Live' })).toBeNull()
    fireEvent.click(within(screen.getByRole('group', { name: 'Filter runs by area' })).getByRole('button', { name: 'All' }))

    FakeEventSource.latest.send('run.updated', host.finish('2', 'Backed up 1284 files'))
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Live' })).toBeNull())
    const runs = within(await region('Runs'))
    expect(await runs.findByText(/Backed up 1284 files/)).toBeTruthy()
    expect(within(runs.getByRole('list')).queryByText('Running')).toBeNull()
  })

  it('shows a run as soon as it starts elsewhere', async () => {
    open('/admin/activity')
    await region('Runs')
    expect(screen.queryByRole('region', { name: 'Live' })).toBeNull()
    FakeEventSource.latest.send('run.updated', host.start('security.scan', 'Scan images for vulnerabilities', 'images'))
    expect(within(await region('Live')).getByText('1 in progress')).toBeTruthy()
  })
})
