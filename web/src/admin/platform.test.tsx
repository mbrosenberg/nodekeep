import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { BackupsStatus, Baseline, BaselineControl, Container, Firewall, FirewallRule, HostStatus, ImageUpdate, Launcher, SelfUpgrade, Stack, UpdatesStatus } from '../api/client'
import { LiveProvider } from '../components/LiveProvider'
import { AccountContext } from '../lib/account'
import { BackupsPage } from './BackupsPage'
import { FirewallPage } from './FirewallPage'
import { PlatformContainersPage } from './PlatformContainersPage'
import { PlatformHostPage } from './PlatformHostPage'
import { SettingsPage } from './SettingsPage'
import { at, container, FakeEventSource, finding, hardening, imageUpdate, posture, run, scanned, sha, TestServer, user } from './testServer'


const launcher: Launcher = {
  groups: [],
  instance: { baseDomain: 'home.example.net', version: 'v0.4.0', adminGroup: 'nodekeep-admins', hostname: 'node.example.net', os: 'Debian 13' },
  adminLinks: { traefik: 'https://traefik.home.example.net/', openbao: 'https://openbao.home.example.net/', other: 'javascript:alert(1)' },
}

const hostStatus: HostStatus = {
  hostname: 'node.example.net',
  os: 'Debian 13',
  kernel: '6.12.0',
  arch: 'arm64',
  uptime_seconds: 1_051_661,
  cpu_percent: 12,
  cpu_count: 4,
  load_average: [0.42, 0.38, 0.31],
  memory: { total_bytes: 1_929_379_840, used_bytes: 1_061_158_912, available_bytes: 868_220_928 },
  swap: { total_bytes: 1_929_379_840, used_bytes: 222_298_112, zram: true },
  root_disk: { total_bytes: 916_000_000_000, used_bytes: 24_000_000_000, available_bytes: 892_000_000_000 },
  observed_at: at,
}

function control(id: string, name: string, status: BaselineControl['status'], summary = ''): BaselineControl {
  return { id, name, category: 'Containers', status, summary }
}

function rule(port: string, proto: FirewallRule['proto'], comment: string, values: Partial<FirewallRule> = {}): FirewallRule {
  return { port, proto, direction: 'in', source: '', action: 'allow', comment, protected: false, interface: '', spec: `allow ${port}/${proto} comment '${comment}'`, managed: true, ...values }
}

const traefik = container('traefik', 'traefik', { image: 'demo/traefik:3.8.1', service: 'traefik', group: 'platform', scope: 'platform', role: 'ingress' })
const openbao = container('openbao', 'openbao', { image: 'demo/openbao:2.7.4', service: 'openbao', group: 'platform', scope: 'platform', role: 'secret-store' })
const nodekeep = container('nodekeep-server', 'nodekeep', { image: 'demo/nodekeep:0.4.0', service: 'server', group: 'platform', scope: 'platform', role: 'control-plane' })
const photos = container('photos-web', 'photos', { image: 'demo/photos:2.4.1' })

const findings = [finding(6, 'medium', { package: 'acme-client', installed_version: '4.2.0', fixed_version: '4.2.1', target: traefik.image, container_names: ['traefik'], stack_name: 'traefik', scope: 'platform' })]

function stack(name: string, drift: Stack['drift']): Stack {
  return { name, path: `stacks/${name}/compose.yaml`, drift, message: '', services: [name], images: [`demo/${name}:1`], change_count: drift === 'drifted' ? 1 : 0, running_containers: 1, total_containers: 1, scope: 'platform', role: 'ingress' }
}

class Server extends TestServer {
  refusal?: string
  /** While set, the host does not answer the request for a scan. */
  gate?: Promise<void>
  containers: Container[] = [photos, nodekeep, openbao, traefik]
  imageUpdates: ImageUpdate[] = [
    imageUpdate('traefik', '3.8.1', '3.8.3', { service: 'traefik', container_names: ['traefik'], scope: 'platform' }),
    imageUpdate('openbao', '2.7.4', null, { service: 'openbao', container_names: ['openbao'], scope: 'platform' }),
  ]
  stacks: Stack[] = [stack('traefik', 'in_sync'), stack('openbao', 'drifted')]
  baseline: Baseline = {
    playbook: 'site.yml',
    status: 'drifted',
    runner: { status: 'ready', message: '' },
    last_checked_at: at,
    last_applied_at: null,
    controls: [
      control('ssh-root-login', 'SSH root login disabled', 'pass', 'Matches the playbook.'),
      control('unattended-upgrades', 'Unattended upgrades enabled', 'pass', 'Matches the playbook.'),
      control('docker-log-rotation', 'Docker daemon log rotation', 'drifted', 'Differs from the playbook: Configure the Docker daemon.'),
    ],
  }
  updates: UpdatesStatus = {
    status: 'ready',
    message: '',
    updates: ['libc6', 'openssl', 'sudo', 'tzdata'].map((name) => ({ package: name, current_version: '1.0-1', candidate_version: '1.0-2', security: name !== 'tzdata', origin: 'Debian' })),
    total_count: 4,
    security_count: 3,
    held_back_count: 1,
    reboot_required: true,
    last_checked_at: at,
    schedule: { updates: 'Sundays at 05:00', reboot: '' },
  }
  firewall: Firewall = {
    status: 'ready',
    message: '',
    enabled: true,
    default_incoming: 'deny',
    default_outgoing: 'allow',
    rules: [
      rule('22', 'tcp', 'SSH', { protected: true }),
      rule('443', 'tcp', 'HTTPS'),
      rule('53', '', 'DNS for the home network', { source: '192.168.1.0/24' }),
      rule('8080', 'tcp', 'Temporary test'),
      rule('', '', '', { direction: '', action: '', spec: 'route allow proto tcp from 192.168.1.0/24 to 172.18.0.0/16 port 8443', managed: false }),
    ],
    ssh_ports: [22],
    sync_state: 'drifted',
    desired: { default_incoming: 'deny', default_outgoing: 'allow', rules: [] },
    desired_message: '',
    changes: [
      { kind: 'add_rule', rule: rule('443', 'udp', 'HTTP/3'), policy: null },
      { kind: 'remove_rule', rule: rule('8080', 'tcp', 'Temporary test'), policy: null },
    ],
    commit_sha: sha,
    observed_at: at,
  }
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
  upgrade: SelfUpgrade = {
    status: 'ready',
    message: '',
    current_version: 'v0.4.0',
    latest_version: 'v0.4.1',
    update_available: true,
    release_url: 'https://releases.example.net/nodekeep/v0.4.1',
    release_notes: "## What's changed\n\n- The firewall page shows what an apply would change.\n- Scans of a single image keep the other findings.\n\n<img src=x onerror=alert(1)> [a link](https://example.com/)",
    published_at: '2026-12-26T14:00:00Z',
    checked_at: at,
    last_upgrade: { status: 'succeeded', target_version: 'v0.4.0', previous_version: 'v0.3.2', actor: 'alex@example.com (admin)', started_at: at, finished_at: at, message: 'Nodekeep v0.4.0 is running.' },
  }

  accepted(id: string, kind: string, title: string): Response {
    if (this.refusal) return Response.json({ title: 'Conflict', status: 409, detail: this.refusal }, { status: 409 })
    return Response.json(this.start(id, kind, title), { status: 202 })
  }

  /** Accepts a run, but only after a step-up. */
  protected(id: string, kind: string, title: string): Response {
    return this.steppedUp ? this.accepted(id, kind, title) : this.startProtected(run(id, kind))
  }

  override answer(request: string): Response | Promise<Response> {
    switch (request) {
      case 'GET /api/v1/admin/host':
        return Response.json(hostStatus)
      case 'GET /api/v1/admin/containers':
        return Response.json({ docker_available: true, containers: this.containers, observed_at: at })
      case 'GET /api/v1/admin/git':
        return Response.json({ repository: 'nodekeep-config', branch: 'main', commit: { sha, message: 'Update Docs', author: 'Alex', timestamp: at }, sync_state: 'synced', message: '', synced_at: at, stack_count: 2, drift_count: 1, observed_at: at })
      case 'POST /api/v1/admin/git/sync':
        return Response.json({ run_id: this.start('g1', 'git.sync', 'Sync configuration').id, git: { repository: 'nodekeep-config', branch: 'main', commit: null, sync_state: 'synced', message: '', synced_at: at, stack_count: 2, drift_count: 0, observed_at: at } })
      case 'GET /api/v1/admin/stacks':
        return Response.json({ docker_available: true, commit_sha: sha, stacks: this.stacks, observed_at: at })
      case 'GET /api/v1/admin/posture':
        return Response.json(posture(findings, [scanned(traefik.image, findings, { container_names: ['traefik'], stack_name: 'traefik', scope: 'platform' }), scanned(openbao.image, findings, { container_names: ['openbao'], scope: 'platform' })]))
      case 'GET /api/v1/admin/image-updates':
        return Response.json({ enabled: true, docker_available: true, updates: this.imageUpdates, observed_at: at })
      case 'GET /api/v1/admin/hardening':
        return Response.json({
          docker_available: true,
          containers: [hardening(traefik, { no_public_ports: 'expected', read_only_rootfs: 'finding' }), hardening(openbao), hardening(nodekeep, { isolated_from_control_net: 'expected' })],
          observed_at: at,
        })
      case 'GET /api/v1/admin/runs?limit=100':
        return Response.json({ runs: Object.values(this.runs) })
      case 'GET /api/v1/admin/baseline':
        return Response.json(this.baseline)
      case 'GET /api/v1/admin/updates':
        return Response.json(this.updates)
      case 'GET /api/v1/admin/firewall':
        return Response.json(this.firewall)
      case 'GET /api/v1/admin/backups':
        return Response.json(this.backups)
      case 'GET /api/v1/admin/self-upgrade':
        return Response.json(this.upgrade)
      case 'POST /api/v1/admin/baseline/check':
        return this.accepted('c1', 'baseline.check', 'Check host baseline')
      case 'POST /api/v1/admin/baseline/apply':
        return this.protected('a1', 'baseline.apply', 'Apply host baseline')
      case 'POST /api/v1/admin/firewall/apply':
        return this.protected('f1', 'firewall.apply', 'Apply firewall rules')
      case 'POST /api/v1/admin/self-upgrade/apply':
        return this.protected('u1', 'self.upgrade', 'Upgrade Nodekeep to v0.4.1')
      case 'POST /api/v1/admin/backups/run':
        return this.accepted('b1', 'backup.run', 'Back up the host')
      case 'POST /api/v1/admin/backups/restore-test':
        return this.accepted('t1', 'backup.restore_test', 'Test a restore')
      case 'POST /api/v1/admin/posture/scan': {
        const accept = () => this.accepted('s1', 'security.scan', 'Scan images for vulnerabilities')
        return this.gate ? this.gate.then(accept) : accept()
      }
    }
    return super.answer(request)
  }
}

let server: Server

beforeEach(() => {
  server = new Server()
  server.install('/admin/platform/host')
  vi.stubGlobal('EventSource', FakeEventSource)
})

function open(page: ReactNode, address?: string) {
  if (address) window.history.replaceState(null, '', address)
  render(
    <AccountContext value={{ user, launcher, switchRole: vi.fn(), signOut: vi.fn() }}>
      <LiveProvider admin>{page}</LiveProvider>
    </AccountContext>,
  )
}

const region = async (name: string) => within(await screen.findByRole('region', { name }))
const button = (name: string | RegExp) => screen.getByRole<HTMLButtonElement>('button', { name })
const progress = () => screen.getByRole('region', { name: 'Run progress' })
/** Confirms the identity in the dialog that asks for it. */
const stepUp = async () => fireEvent.click(within(await screen.findByRole('dialog', { name: 'Confirm it’s you' })).getByRole('button', { name: 'Simulate passkey' }))

describe('Host', () => {
  it('shows the machine, its resources, and its certificate', async () => {
    open(<PlatformHostPage />)
    expect(await screen.findByText('node.example.net')).toBeTruthy()
    expect(screen.getByText(/^Debian 13 · kernel/).textContent).toBe('Debian 13 · kernel 6.12.0 · arm64 · up 12d 4h')
    expect((await region('CPU')).getByText('4 cores · load 0.42 · 0.38 · 0.31')).toBeTruthy()
    expect((await region('Memory')).getByRole('progressbar', { name: 'Memory in use' }).getAttribute('aria-valuenow')).toBe('55')
    expect((await region('zram swap')).getByText('Compressed memory')).toBeTruthy()
    const certificate = await region('TLS certificate')
    expect(await certificate.findByText('61 days left')).toBeTruthy()
    expect(certificate.getByText('home.example.net, *.home.example.net')).toBeTruthy()
  })

  it('shows the pending updates of the operating system, apart from the images', async () => {
    open(<PlatformHostPage />)
    const updates = await region('Host OS updates')
    expect(await updates.findByText('3 security updates pending')).toBeTruthy()
    expect(updates.getByText('apt · separate from container images')).toBeTruthy()
    expect(updates.getByText('Reboot required')).toBeTruthy()
    // The first few are enough to recognize what is pending. The review lists all.
    expect(within(updates.getByRole('list', { name: 'Pending updates' })).getAllByRole('listitem')).toHaveLength(3)
    expect(updates.getByText('and 1 more')).toBeTruthy()

    fireEvent.click(updates.getByRole('button', { name: 'Review & patch host' }))
    const review = within(await screen.findByRole('dialog', { name: 'Review host updates' }))
    expect(within(review.getByRole('list', { name: 'Pending updates' })).getAllByRole('listitem')).toHaveLength(4)
    expect(review.getByText(/does not install 1 more update/)).toBeTruthy()
    expect(review.getByText('Sundays at 05:00')).toBeTruthy()
    expect(review.getByText('Not configured')).toBeTruthy()
    fireEvent.click(review.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(server.changes()).toEqual([])
  })

  it('claims nothing on a host without apt', async () => {
    server.updates = { ...server.updates, status: 'unavailable', message: 'This host has no apt-get.', updates: [], total_count: 0, security_count: 0, reboot_required: false, last_checked_at: null }
    open(<PlatformHostPage />)
    const updates = await region('Host OS updates')
    expect(await updates.findByText('This host has no apt-get.')).toBeTruthy()
    expect(updates.getByText('Updates are not available')).toBeTruthy()
    expect(updates.getByRole<HTMLButtonElement>('button', { name: 'Review & patch host' }).disabled).toBe(true)
    expect(updates.queryByText('Up to date')).toBeNull()
  })

  it('reports a step-up that failed in the same window, once', async () => {
    open(<PlatformHostPage />, '/admin/platform/host?step_up=failed')
    expect(await screen.findByText('Your identity was not confirmed, so nothing was changed on the host.')).toBeTruthy()
    expect(window.location.search).toBe('')
    // It is no longer true once the user tries again.
    fireEvent.click(await screen.findByRole('button', { name: 'Apply baseline' }))
    expect(await screen.findByRole('dialog')).toBeTruthy()
    expect(screen.queryByText(/was not confirmed/)).toBeNull()
  })
})

describe('Host baseline', () => {
  it('lists the controls that need attention, and keeps the passing ones behind a summary', async () => {
    open(<PlatformHostPage />)
    const card = await region('Host baseline')
    expect(await card.findByText('1 drifted')).toBeTruthy()
    const attention = within(card.getByRole('list', { name: 'Controls that need attention' })).getAllByRole('listitem')
    expect(attention.map((item) => item.textContent)).toEqual(['Docker daemon log rotationContainers · Differs from the playbook: Configure the Docker daemon.Drifted'])

    const passing = card.getByRole('button', { name: 'Passing controls — 2/3 passed · 1 drifted' })
    expect(passing.getAttribute('aria-expanded')).toBe('false')
    expect(card.queryByText('SSH root login disabled')).toBeNull()
    fireEvent.click(passing)
    expect(within(card.getByRole('list', { name: 'Passing controls' })).getAllByRole('listitem')).toHaveLength(2)
    expect(card.getByText('site.yml')).toBeTruthy()
    expect(card.getByText(/applied never/)).toBeTruthy()
  })

  it('checks the host without a step-up', async () => {
    open(<PlatformHostPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Check baseline' }))
    await waitFor(() => expect(progress().dataset.status).toBe('running'))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(button('Checking…').disabled).toBe(true)
    expect(button('Apply baseline').disabled).toBe(true)
    expect(server.changes()).toEqual(['POST /api/v1/admin/baseline/check'])
  })

  it('applies the playbook after a step-up, and loads the controls again', async () => {
    const applied = 'POST /api/v1/admin/baseline/apply'
    open(<PlatformHostPage />)
    const card = await region('Host baseline')
    fireEvent.click(await card.findByRole('button', { name: 'Apply baseline' }))
    expect(await card.findByText('Waiting for you to confirm your identity…')).toBeTruthy()
    expect(progress().dataset.status).toBe('queued')
    await stepUp()
    await waitFor(() => expect(progress().dataset.status).toBe('running'))
    expect(server.changes()).toEqual([applied, 'POST /api/v1/demo/step-up', applied])
    expect(await card.findByText(/^Step-up active/)).toBeTruthy()
    expect(await card.findByText('Log of a1')).toBeTruthy()

    server.baseline = { ...server.baseline, status: 'pass', last_applied_at: at, controls: server.baseline.controls.map((item) => ({ ...item, status: 'pass' })) }
    server.finish('a1', '3 of 3 controls pass')
    await waitFor(() => expect(progress().dataset.status).toBe('succeeded'))
    expect(await card.findByRole('button', { name: 'Passing controls — 3/3 passed' })).toBeTruthy()
    expect(card.queryByRole('list', { name: 'Controls that need attention' })).toBeNull()
    expect(card.queryByText('1 drifted')).toBeNull()
  })

  it('does nothing if the user cancels the step-up', async () => {
    open(<PlatformHostPage />)
    const card = await region('Host baseline')
    fireEvent.click(await card.findByRole('button', { name: 'Apply baseline' }))
    fireEvent.click(within(await screen.findByRole('dialog', { name: 'Confirm it’s you' })).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(card.getByRole<HTMLButtonElement>('button', { name: 'Apply baseline' }).disabled).toBe(false))
    expect(card.queryByRole('alert')).toBeNull()
    expect(card.queryByRole('region', { name: 'Run progress' })).toBeNull()
    expect(server.changes()).toEqual(['POST /api/v1/admin/baseline/apply'])
  })

  it.each<[string, Partial<Baseline>, string]>([
    ['nothing is configured', { playbook: '', status: 'unknown', runner: { status: 'unavailable', message: '' }, controls: [] }, '--baseline-dir'],
    [
      'Ansible is missing',
      { status: 'unknown', runner: { status: 'unavailable', message: 'Ansible is not installed.' }, controls: [control('zram-swap', 'zram compressed swap active', 'unknown')] },
      'Ansible is not installed.',
    ],
  ])('offers no actions if %s', async (_name, state, text) => {
    Object.assign(server.baseline, state)
    open(<PlatformHostPage />)
    const card = await region('Host baseline')
    expect(await card.findByText(text)).toBeTruthy()
    expect(button('Check baseline').disabled).toBe(true)
    expect(button('Apply baseline').disabled).toBe(true)
  })
})

describe('Platform containers', () => {
  const row = async (name: string) => within(await within(await screen.findByRole('list', { name: 'Platform containers' })).findByRole('listitem', { name }))

  it('lists the services of the platform, apart from the applications', async () => {
    open(<PlatformContainersPage />)
    const list = await screen.findByRole('list', { name: 'Platform containers' })
    await waitFor(() => expect(Array.from(list.children).map((item) => item.getAttribute('aria-label'))).toEqual(['traefik', 'openbao', 'nodekeep-server']))
    expect(screen.queryByText('photos-web')).toBeNull()
    const proxy = await row('traefik')
    expect(proxy.getByText('Traefik')).toBeTruthy()
    expect(proxy.getByText('Reverse proxy · demo/traefik:3.8.1')).toBeTruthy()
    expect(await proxy.findByText('3.8.1')).toBeTruthy()
    expect(proxy.getByText('3.8.3')).toBeTruthy()
    expect(proxy.getByRole('button', { name: 'Update image of traefik to 3.8.3' })).toBeTruthy()
    expect(await proxy.findByRole('button', { name: 'View CVEs of traefik: 1 Medium · 1 fixable' })).toBeTruthy()
    expect(proxy.getByText(/^Scanned/)).toBeTruthy()

    const store = await row('openbao')
    expect(await store.findByText('· up to date')).toBeTruthy()
    expect(await store.findByRole('button', { name: 'View CVEs of openbao: Clean' })).toBeTruthy()
    expect(store.queryByRole('button', { name: /^Update image/ })).toBeNull()
    expect((await row('nodekeep-server')).getByRole('button', { name: 'View CVEs of nodekeep-server: Not scanned' })).toBeTruthy()
  })

  it('links to the admin interfaces, the upgrade of Nodekeep, and the review of a drifted stack', async () => {
    open(<PlatformContainersPage />)
    const link = (await row('traefik')).getByRole('link', { name: 'Admin UI of Traefik (opens in a new tab)' })
    expect(link.getAttribute('href')).toBe('https://traefik.home.example.net/')
    expect(link.getAttribute('target')).toBe('_blank')
    expect(link.getAttribute('rel')).toBe('noopener noreferrer')
    expect((await row('nodekeep-server')).queryByRole('link', { name: /Admin UI/ })).toBeNull()
    expect((await (await row('nodekeep-server')).findByRole('link', { name: 'Upgrade to v0.4.1' })).getAttribute('href')).toBe('/admin/settings')

    const store = await row('openbao')
    fireEvent.click(await store.findByRole('button', { name: 'Review and apply openbao' }))
    expect(window.location.search).toBe('?stack=openbao')
    expect(await screen.findByRole('dialog', { name: 'openbao' })).toBeTruthy()
    expect((await row('traefik')).queryByRole('button', { name: /^Review/ })).toBeNull()
  })

  it('links only to admin interfaces that are pages of the web', async () => {
    // The key of the link is the stack, and its address is no page.
    server.containers = [...server.containers, container('other', 'other', { image: 'demo/other:1', group: 'platform', scope: 'platform', role: 'dns' })]
    open(<PlatformContainersPage />)
    expect((await row('other')).queryByRole('link')).toBeNull()
    expect((await row('traefik')).getByRole('link', { name: 'Admin UI of Traefik (opens in a new tab)' })).toBeTruthy()
  })

  it('lists the stacks of the platform that have no containers, so that they can be applied', async () => {
    server.stacks = [...server.stacks, { ...stack('coredns', 'missing'), running_containers: 0, total_containers: 0 }, { ...stack('pocket-id', 'failed'), message: 'compose.yaml cannot be read.' }]
    open(<PlatformContainersPage />)
    const list = within(await screen.findByRole('list', { name: 'Stacks without containers' }))
    expect(list.getAllByRole('listitem').map((item) => item.getAttribute('aria-label'))).toEqual(['coredns', 'pocket-id'])
    const missing = within(list.getByRole('listitem', { name: 'coredns' }))
    expect(missing.getByText('Missing')).toBeTruthy()
    expect(missing.getByText('stacks/coredns/compose.yaml')).toBeTruthy()
    const failed = within(list.getByRole('listitem', { name: 'pocket-id' }))
    expect(failed.getByText('compose.yaml cannot be read.')).toBeTruthy()
    expect(failed.getByRole('button', { name: 'Review pocket-id' })).toBeTruthy()

    fireEvent.click(missing.getByRole('button', { name: 'Review and apply coredns' }))
    expect(window.location.search).toBe('?stack=coredns')
    expect(await screen.findByRole('dialog', { name: 'coredns' })).toBeTruthy()
  })

  it('lists no stacks apart from the containers if each has some', async () => {
    open(<PlatformContainersPage />)
    await row('traefik')
    await waitFor(() => expect(server.requests).toContain('GET /api/v1/admin/stacks'))
    expect(await (await row('openbao')).findByRole('button', { name: 'Review and apply openbao' })).toBeTruthy()
    expect(screen.queryByRole('list', { name: 'Stacks without containers' })).toBeNull()
  })

  it('summarizes the hardening, and marks what the role requires as expected', async () => {
    open(<PlatformContainersPage />)
    const proxy = await row('traefik')
    const summary = await proxy.findByRole('button', { name: 'Runtime hardening — 7/9 passed · 1 to fix · 1 expected for its role' })
    expect(summary.getAttribute('aria-expanded')).toBe('false')
    expect(proxy.queryByRole('list')).toBeNull()
    fireEvent.click(summary)
    const facts = within(proxy.getByRole('list', { name: 'Hardening checks of traefik' })).getAllByRole('listitem').map((item) => item.textContent)
    expect(facts).toHaveLength(9)
    // What needs attention comes first, then what is expected, then what passed.
    expect(facts[0]).toBe('Read-only root file systemNeeds attentionReason for read_only_rootfs.')
    expect(facts[1]).toBe('No public portsExpected for the reverse proxyReason for no_public_ports.')
    expect(facts[2]).toBe('Runs without root')

    expect((await row('openbao')).getByRole('button', { name: 'Runtime hardening — 9/9 passed' })).toBeTruthy()
    // An expected exception alone is no finding.
    expect((await row('nodekeep-server')).getByRole('button', { name: 'Runtime hardening — 8/9 passed · 1 expected for its role' })).toBeTruthy()
  })

  it('scans the image of one container: queued, scanning, then done', async () => {
    let accept: () => void = () => undefined
    server.gate = new Promise((resolve) => (accept = resolve))
    open(<PlatformContainersPage />)
    const proxy = await row('traefik')
    fireEvent.click(proxy.getByRole('button', { name: 'Scan image of traefik' }))
    const status = await proxy.findByRole('status', { name: 'Scan of traefik' })
    expect(status.dataset.phase).toBe('queued')
    expect(proxy.getByRole('button', { name: 'Scan image of traefik' }).textContent).toBe('Queued…')
    expect(server.bodies).toEqual([{ container: 'traefik' }])
    expect((await row('openbao')).getByRole<HTMLButtonElement>('button', { name: 'Scan image of openbao' }).disabled).toBe(true)

    accept()
    await waitFor(() => expect(status.dataset.phase).toBe('scanning'))
    expect(proxy.getByRole('button', { name: 'Scan image of traefik' }).textContent).toBe('Scanning…')
    expect(within(status).getByRole('progressbar')).toBeTruthy()

    server.finish('s1', 'Found 1 vulnerability in 1 image')
    await waitFor(() => expect(status.dataset.phase).toBe('done'))
    expect(within(status).getByText('Found 1 vulnerability in 1 image')).toBeTruthy()
    expect(proxy.getByRole('button', { name: 'Scan image of traefik' }).textContent).toBe('Scan image')
    expect(server.requests.filter((request) => request === 'GET /api/v1/admin/posture')).toHaveLength(2)
  })

  it('opens the CVEs of a container in a drawer, which Escape closes', async () => {
    open(<PlatformContainersPage />, '/admin/platform/containers?cves=traefik')
    const dialog = await screen.findByRole('dialog', { name: 'CVEs of traefik' })
    const drawer = within(dialog)
    const [item] = await drawer.findAllByRole('listitem')
    expect(item?.getAttribute('aria-label')).toBe('CVE-2099-0006')
    expect(within(item as HTMLElement).getByText('acme-client')).toBeTruthy()
    expect(within(item as HTMLElement).getByText('4.2.0')).toBeTruthy()
    expect(within(item as HTMLElement).getByText('4.2.1')).toBeTruthy()
    expect(within(item as HTMLElement).getByText('Fixable')).toBeTruthy()
    expect(drawer.getByRole('button', { name: 'Rescan image' })).toBeTruthy()
    expect(drawer.getByRole('button', { name: 'Update image to 3.8.3' })).toBeTruthy()
    expect(drawer.getByRole('button', { name: 'Close' })).toBeTruthy()

    // The browser closes a modal dialog on Escape, and reports that with this event.
    fireEvent(dialog, new Event('cancel', { cancelable: true }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(window.location.search).toBe('')
  })

  it.each(['photos-web', 'nothing'])('opens no drawer for %s, which is no container of the platform', async (name) => {
    open(<PlatformContainersPage />, `/admin/platform/containers?cves=${name}`)
    await row('traefik')
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})

describe('Firewall', () => {
  const rows = () => within(screen.getByRole('table', { name: 'Firewall rules' })).getAllByRole('row').slice(1).map((row) => Array.from(row.querySelectorAll('td')).map((cell) => cell.textContent))

  it('shows the rules of the host next to firewall.yaml', async () => {
    open(<FirewallPage />)
    expect(await screen.findByText('Incoming: Deny')).toBeTruthy()
    expect(screen.getByText('Outgoing: Allow')).toBeTruthy()
    expect(screen.getByText('Git-managed · firewall.yaml')).toBeTruthy()
    expect(screen.getByText('Drifted from Git')).toBeTruthy()
    expect(rows()).toEqual([
      ['Port / protocol22/tcp', 'ActionAllow in', 'SourceAny', 'NoteSSH', 'StatusProtected'],
      ['Port / protocol443/tcp', 'ActionAllow in', 'SourceAny', 'NoteHTTPS', 'StatusSynced'],
      ['Port / protocol53/tcp+udp', 'ActionAllow in', 'Source192.168.1.0/24', 'NoteDNS for the home network', 'StatusSynced'],
      ['Port / protocol8080/tcp', 'ActionAllow in', 'SourceAny', 'NoteTemporary test', 'StatusNot in Git · will be removed'],
      ['Port / protocol443/udp', 'ActionAllow in', 'SourceAny', 'NoteHTTP/3', 'StatusPending in Git'],
    ])
    // A rule in a form that Nodekeep does not manage is left alone, and out of the way.
    const others = screen.getByRole('button', { name: 'Rules that Nodekeep leaves alone — 1 rule in a form that it does not manage' })
    expect(screen.queryByText(/^route allow/)).toBeNull()
    fireEvent.click(others)
    expect(screen.getByText('route allow proto tcp from 192.168.1.0/24 to 172.18.0.0/16 port 8443')).toBeTruthy()
  })

  it('tells that SSH stays reachable', async () => {
    open(<FirewallPage />)
    const note = await screen.findByRole('note', { name: 'SSH lockout protection' })
    expect(note.textContent).toBe('SSH lockout protection active — Nodekeep never removes 22/tcp, never adds a rule that blocks SSH on port 22, and never turns the firewall off.')
  })

  it('shows what an apply would change, and applies it after a step-up', async () => {
    const applied = 'POST /api/v1/admin/firewall/apply'
    open(<FirewallPage />)
    const pending = await region('Pending changes')
    expect(pending.getByText('What an apply of firewall.yaml at c4e8a17 would do, in this order')).toBeTruthy()
    expect(within(pending.getByRole('list', { name: 'Pending changes' })).getAllByRole('listitem').map((item) => item.textContent)).toEqual([
      '+Add: Allow in 443/udp from anyHTTP/3',
      '−Remove: Allow in 8080/tcp from anyTemporary test',
    ])

    fireEvent.click(pending.getByRole('button', { name: 'Apply 2 changes' }))
    expect(await screen.findByText('Waiting for you to confirm your identity…')).toBeTruthy()
    expect(server.changes()).toEqual([applied])
    await stepUp()
    await waitFor(() => expect(progress().dataset.status).toBe('running'))
    // The apply names the commit that was reviewed, so that the host refuses another one.
    expect(server.bodies).toEqual([{ commit_sha: sha }, { commit_sha: sha }])
    expect(server.changes()).toEqual([applied, 'POST /api/v1/demo/step-up', applied])
    expect(button('Applying…').disabled).toBe(true)
    expect(await screen.findByText(/^Step-up active/)).toBeTruthy()

    server.firewall = { ...server.firewall, sync_state: 'synced', changes: [], rules: [...server.firewall.rules.filter((item) => item.port !== '8080'), rule('443', 'udp', 'HTTP/3')] }
    server.finish('f1', 'Applied firewall.yaml: added 1 rule, removed 1 rule')
    await waitFor(() => expect(progress().dataset.status).toBe('succeeded'))
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Pending changes' })).toBeNull())
    expect(screen.queryByText('Drifted from Git')).toBeNull()
    expect(rows().map((cells) => cells.at(-1))).toEqual(['StatusProtected', 'StatusSynced', 'StatusSynced', 'StatusSynced'])
  })

  it('names changes of the defaults and of the firewall itself', async () => {
    server.firewall = {
      ...server.firewall,
      enabled: false,
      default_incoming: null,
      changes: [
        { kind: 'enable', rule: null, policy: null },
        { kind: 'set_default_incoming', rule: null, policy: 'deny' },
      ],
    }
    open(<FirewallPage />)
    const pending = await region('Pending changes')
    expect(within(pending.getByRole('list', { name: 'Pending changes' })).getAllByRole('listitem').map((item) => item.textContent)).toEqual([
      '~Change: Turn the firewall on',
      '~Change: Set the default for incoming connections to deny',
    ])
    expect(screen.getByText('Firewall is off')).toBeTruthy()
    expect(screen.queryByText(/^Incoming:/)).toBeNull()
  })

  it('refuses to apply a file that would lock SSH out', async () => {
    server.firewall = { ...server.firewall, desired_message: 'firewall.yaml would remove the rule that permits SSH on port 22.' }
    open(<FirewallPage />)
    expect(await screen.findByText('firewall.yaml would remove the rule that permits SSH on port 22.')).toBeTruthy()
    expect(button('Apply 2 changes').disabled).toBe(true)
  })

  it.each<[string, Partial<Firewall>, RegExp]>([
    ['the repository has no firewall.yaml', { sync_state: 'unmanaged', desired: null, changes: [] }, /^The configuration repository has no/],
    ['the agent has no access', { status: 'unavailable', message: 'The host agent may not read the firewall.', rules: [], changes: [] }, /may not read the firewall/],
  ])('offers no apply if %s', async (_name, state, text) => {
    server.firewall = { ...server.firewall, ...state }
    open(<FirewallPage />)
    expect(await screen.findByText(text)).toBeTruthy()
    expect(screen.queryByRole('button', { name: /^Apply/ })).toBeNull()
    expect(screen.queryByText('Git-managed · firewall.yaml')).toBeNull()
  })

  it('reports a step-up that failed in the same window', async () => {
    open(<FirewallPage />, '/admin/platform/firewall?step_up=failed')
    expect(await screen.findByText('Your identity was not confirmed, so the firewall was not changed.')).toBeTruthy()
    expect(window.location.search).toBe('')
  })
})

describe('Backups', () => {
  it('shows the last results, the repository, and the snapshots', async () => {
    open(<BackupsPage />)
    const last = await region('Last backup')
    expect(last.getByText(/^Succeeded/)).toBeTruthy()
    expect(last.getByText('00abcdef')).toBeTruthy()
    expect((await region('Restore test')).getByText(/1,284 files verified in 41s/)).toBeTruthy()
    expect(screen.getByText('rest:https://backup.example.net/node')).toBeTruthy()
    expect(screen.getByText(/backups Daily at 03:00 · restore tests/).textContent).toContain('restore tests not configured')
    expect(screen.getByText('14 snapshots in the repository, latest first')).toBeTruthy()
    expect(screen.getByText('2.1 GiB')).toBeTruthy()
    // A healthy repository needs no badge.
    expect(screen.queryByText('Healthy')).toBeNull()

    const rows = () => within(screen.getByRole('table', { name: 'Snapshots' })).getAllByText(/^\d\dabcdef$/)
    expect(rows()).toHaveLength(10)
    fireEvent.click(button('Show all 12'))
    expect(rows()).toHaveLength(12)
    fireEvent.change(screen.getByRole('searchbox', { name: 'Filter' }), { target: { value: 'Photos' } })
    expect(rows().map((element) => element.textContent)).toEqual(['03abcdef'])
  })

  it('does not filter by a text whose field is gone, because the list has become short', async () => {
    open(<BackupsPage />)
    const rows = () => within(screen.getByRole('table', { name: 'Snapshots' })).getAllByText(/^\d\dabcdef$/)
    fireEvent.change(await screen.findByRole('searchbox', { name: 'Filter' }), { target: { value: 'photos' } })
    expect(rows()).toHaveLength(1)
    server.backups = { ...server.backups, snapshots: server.backups.snapshots.slice(0, 3), snapshot_count: 3 }
    fireEvent.click(button('Run backup now'))
    await waitFor(() => expect(progress().dataset.status).toBe('running'))
    server.finish('b1', 'Backed up 1284 files')
    await waitFor(() => expect(screen.queryByRole('searchbox', { name: 'Filter' })).toBeNull())
    expect(rows()).toHaveLength(3)
  })

  it('runs a backup, then a restore test, and shows the latest run', async () => {
    open(<BackupsPage />)
    fireEvent.click(await screen.findByRole('button', { name: 'Run backup now' }))
    await waitFor(() => expect(progress().dataset.status).toBe('running'))
    expect(within(progress()).getByText('Back up the host')).toBeTruthy()
    expect(button('Backing up…').disabled).toBe(true)
    expect(button('Test restore').disabled).toBe(true)
    server.finish('b1', 'Backed up 1284 files')
    await waitFor(() => expect(progress().dataset.status).toBe('succeeded'))
    expect(server.requests.filter((request) => request === 'GET /api/v1/admin/backups')).toHaveLength(2)

    fireEvent.click(button('Test restore'))
    await waitFor(() => expect(within(progress()).getByText('Test a restore')).toBeTruthy())
    expect(screen.queryByText('Back up the host')).toBeNull()
    expect(button('Testing…').disabled).toBe(true)
    expect(server.changes()).toEqual(['POST /api/v1/admin/backups/run', 'POST /api/v1/admin/backups/restore-test'])
  })

  it('shows a run that somebody else has started', async () => {
    server.start('x1', 'backup.run', 'Back up the host')
    open(<BackupsPage />)
    FakeEventSource.latest.send('connected', { roles: ['admin'] })
    await waitFor(() => expect(progress().dataset.status).toBe('running'))
    expect(button('Backing up…').disabled).toBe(true)
    expect(button('Test restore').disabled).toBe(true)
  })

  it('explains failures', async () => {
    Object.assign(server.backups, {
      status: 'degraded',
      last_backup: { finished_at: at, status: 'failed', snapshot_id: '', message: 'The repository is locked.' },
      last_restore_test: null,
    })
    open(<BackupsPage />)
    expect(await screen.findByText('Needs attention')).toBeTruthy()
    expect(screen.getByText('The repository is locked.')).toBeTruthy()
    // A failure of last night is not one of last month.
    expect((await region('Last backup')).getByText(/^Failed (just now|\d+[mhd] ago)$/)).toBeTruthy()
    expect((await region('Restore test')).getByText('Never tested')).toBeTruthy()
    expect(screen.getByText(/^Nobody knows yet/)).toBeTruthy()
  })

  it.each<[string, Partial<BackupsStatus>, string]>([
    ['nothing is configured', { status: 'not_configured', snapshots: [], snapshot_count: 0 }, '--restic-repository'],
    ['restic is missing', { status: 'unavailable', message: 'Restic is not installed.', snapshots: [], snapshot_count: 0, observed_at: null }, 'Restic is not installed.'],
  ])('offers no actions if %s', async (_name, state, text) => {
    Object.assign(server.backups, state)
    open(<BackupsPage />)
    expect(await screen.findByText(text)).toBeTruthy()
    expect(button('Run backup now').disabled).toBe(true)
    expect(button('Test restore').disabled).toBe(true)
    // Nobody knows whether the repository is empty.
    expect(screen.queryByText(/contains no snapshots/)).toBeNull()
  })
})

describe('Settings', () => {
  const card = () => region('Nodekeep upgrade')

  it('compares the installed version with the latest release', async () => {
    open(<SettingsPage />)
    const upgrade = await card()
    expect(await upgrade.findByText('v0.4.1 is available')).toBeTruthy()
    expect(upgrade.getByText(/^Running v0\.4\.0/).textContent).toMatch(/^Running v0\.4\.0 · released 26 Dec 2026 · checked /)
    const page = upgrade.getByRole('link', { name: 'Release page (opens in a new tab)' })
    expect(page.getAttribute('href')).toBe('https://releases.example.net/nodekeep/v0.4.1')
    expect(page.getAttribute('rel')).toBe('noopener noreferrer')
    expect(within(upgrade.getByRole('list', { name: 'How the upgrade is protected' })).getAllByRole('listitem').map((item) => item.querySelector('b')?.textContent)).toEqual([
      'SHA-256 verified',
      'Automatic rollback',
      'About a minute away',
    ])
    expect(upgrade.getByRole('group', { name: 'Last upgrade' }).textContent).toContain('v0.3.2 → v0.4.0Succeeded')
  })

  it('shows the release notes as text, whatever they contain', async () => {
    open(<SettingsPage />)
    const notes = within(await (await card()).findByRole('group', { name: 'Release notes' }))
    expect(notes.getByText("What's changed")).toBeTruthy()
    expect(notes.getByText('The firewall page shows what an apply would change.')).toBeTruthy()
    // The notes come from another host: no markup, no links, no images.
    expect(notes.getByText('<img src=x onerror=alert(1)> [a link](https://example.com/)')).toBeTruthy()
    expect(notes.queryByRole('link')).toBeNull()
    expect(notes.queryByRole('img')).toBeNull()
    expect(document.querySelector('img[src="x"]')).toBeNull()
  })

  it('shortens long release notes', async () => {
    server.upgrade = { ...server.upgrade, release_notes: Array.from({ length: 12 }, (_, index) => `- Change ${index + 1}`).join('\n') }
    open(<SettingsPage />)
    const notes = within(await (await card()).findByRole('group', { name: 'Release notes' }))
    expect(notes.queryByText('Change 9')).toBeNull()
    fireEvent.click(notes.getByRole('button', { name: 'Show all 12 lines' }))
    expect(notes.getByText('Change 12')).toBeTruthy()
  })

  it('upgrades Nodekeep after a step-up, as a run', async () => {
    const applied = 'POST /api/v1/admin/self-upgrade/apply'
    open(<SettingsPage />)
    const upgrade = await card()
    fireEvent.click(await upgrade.findByRole('button', { name: 'Upgrade now' }))
    expect(await upgrade.findByText('Waiting for you to confirm your identity…')).toBeTruthy()
    await stepUp()
    await waitFor(() => expect(progress().dataset.status).toBe('running'))
    expect(server.bodies).toEqual([{ version: 'v0.4.1' }, { version: 'v0.4.1' }])
    expect(server.changes()).toEqual([applied, 'POST /api/v1/demo/step-up', applied])
    expect(upgrade.getByRole<HTMLButtonElement>('button', { name: 'Upgrading…' }).disabled).toBe(true)
    expect(within(progress()).getByText('Upgrade Nodekeep to v0.4.1')).toBeTruthy()

    server.upgrade = {
      ...server.upgrade,
      current_version: 'v0.4.1',
      update_available: false,
      last_upgrade: { status: 'succeeded', target_version: 'v0.4.1', previous_version: 'v0.4.0', actor: 'alex@example.com (admin)', started_at: at, finished_at: at, message: 'Nodekeep v0.4.1 is running.' },
    }
    server.finish('u1', 'Nodekeep v0.4.1 is running.')
    await waitFor(() => expect(progress().dataset.status).toBe('succeeded'))
    expect(await upgrade.findByText('v0.4.1 is up to date')).toBeTruthy()
    expect(upgrade.queryByRole('button', { name: 'Upgrade now' })).toBeNull()
    expect(upgrade.queryByRole('group', { name: 'Release notes' })).toBeNull()
    expect(upgrade.getByRole('group', { name: 'Last upgrade' }).textContent).toContain('v0.4.0 → v0.4.1Succeeded')
  })

  it('tells that a failed upgrade was rolled back', async () => {
    server.upgrade = {
      ...server.upgrade,
      last_upgrade: { status: 'failed', target_version: 'v0.4.1', previous_version: 'v0.4.0', actor: 'alex@example.com (admin)', started_at: at, finished_at: at, message: 'The new version did not become healthy. v0.4.0 is running again.' },
    }
    open(<SettingsPage />)
    const last = within(await (await card()).findByRole('group', { name: 'Last upgrade' }))
    expect(last.getByText('Rolled back')).toBeTruthy()
    expect(last.getByText('The new version did not become healthy. v0.4.0 is running again.')).toBeTruthy()
  })

  it.each<[string, Partial<SelfUpgrade>, string]>([
    ['the host cannot upgrade itself', { status: 'unavailable', message: 'Nodekeep was not installed with the installer.' }, 'Nodekeep was not installed with the installer.'],
    ['the releases are not known', { latest_version: null, update_available: false, release_notes: '', release_url: '', message: 'The releases could not be read.' }, 'The releases could not be read.'],
  ])('offers no upgrade if %s', async (_name, state, text) => {
    server.upgrade = { ...server.upgrade, ...state }
    open(<SettingsPage />)
    expect(await (await card()).findByText(text)).toBeTruthy()
    const start = screen.queryByRole<HTMLButtonElement>('button', { name: 'Upgrade now' })
    expect(start === null || start.disabled).toBe(true)
  })

  it('does not call a version up to date that it cannot compare with a release', async () => {
    server.upgrade = { ...server.upgrade, latest_version: null, update_available: false, release_notes: '', release_url: '', message: 'The releases could not be read.' }
    open(<SettingsPage />)
    const upgrade = await card()
    expect(await upgrade.findByText('The latest release is not known')).toBeTruthy()
    expect(upgrade.getByText(/^Running v0\.4\.0/)).toBeTruthy()
    expect(upgrade.queryByText(/is up to date/)).toBeNull()
  })

  it('does not link to an address that is no page', async () => {
    server.upgrade = { ...server.upgrade, release_url: 'javascript:alert(1)' }
    open(<SettingsPage />)
    await (await card()).findByText('v0.4.1 is available')
    expect(screen.queryByRole('link', { name: /Release page/ })).toBeNull()
  })

  it('shows the configuration repository, and syncs it', async () => {
    open(<SettingsPage />)
    const repository = await region('Configuration repository')
    expect(await repository.findByText('nodekeep-config')).toBeTruthy()
    expect(repository.getByText('c4e8a17')).toBeTruthy()
    expect(repository.getByText('Update Docs')).toBeTruthy()
    expect(repository.getByText('1 drift')).toBeTruthy()
    fireEvent.click(repository.getByRole('button', { name: 'Sync Git' }))
    expect(await repository.findByRole('button', { name: 'View run #g1' })).toBeTruthy()
    await waitFor(() => expect(repository.queryByText('1 drift')).toBeNull())
  })

  it('links to the admin interfaces that the configuration names', async () => {
    open(<SettingsPage />)
    const links = within(await screen.findByRole('list', { name: 'Admin interfaces' })).getAllByRole('link')
    expect(links.map((link) => [link.getAttribute('aria-label'), link.getAttribute('href'), link.getAttribute('target')])).toEqual([
      ['Traefik (opens in a new tab)', 'https://traefik.home.example.net/', '_blank'],
      ['OpenBao (opens in a new tab)', 'https://openbao.home.example.net/', '_blank'],
    ])
    expect(screen.getByRole('link', { name: 'Open the launcher' }).getAttribute('href')).toBe('/')
    fireEvent.click(screen.getByRole('button', { name: 'This installation — home.example.net' }))
    expect(screen.getByText('nodekeep-admins')).toBeTruthy()
  })
})
