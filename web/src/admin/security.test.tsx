import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Container, ImageUpdate, Launcher, SecurityPosture, UpdatesStatus, Vulnerability, Waiver } from '../api/client'
import { LiveProvider } from '../components/LiveProvider'
import { AccountContext } from '../lib/account'
import { SecurityPage } from './SecurityPage'
import { at, container, FakeEventSource, finding, imageUpdate, posture, scanned, sha, TestServer, user } from './testServer'

const scan = 'POST /api/v1/admin/posture/scan'
const patch = 'POST /api/v1/admin/updates/apply'

const launcher: Launcher = {
  groups: [{ id: 'applications', title: 'Applications', tiles: [{ id: 'photos', name: 'Photos', icon: 'photos', url: 'https://photos.example.net/', status: 'running', requiresStepUp: false }] }],
}

const waiver = { reason: 'Only reachable by family members who are signed in.', expires_at: '2027-02-13T23:59:59Z', expired: false }
const lapsed = { reason: 'Accepted until the next maintenance window.', expires_at: '2026-12-24T23:59:59Z', expired: true }

/** Findings of the host, of the platform, and of two applications: four that can be fixed, one that cannot, one that is waived. */
const findings: Vulnerability[] = [
  finding(1, 'high'),
  finding(101, 'high', { package: 'openssl', installed_version: '3.5.4-1', fixed_version: '3.5.4-2', target: 'host', container_names: [], stack_name: '', scope: 'host' }),
  finding(2, 'medium', { package: 'yaml-reader', installed_version: '3.0.1', fixed_version: '', target: 'demo/recipes:0.9.6', container_names: ['recipes-web'], stack_name: 'recipes', waived: true, waiver }),
  finding(3, 'medium', { package: 'acme-client', installed_version: '4.2.0', fixed_version: '4.2.1', target: 'demo/traefik:3.8.1', container_names: ['traefik'], stack_name: 'traefik', scope: 'platform' }),
  finding(102, 'medium', { package: 'libc6', installed_version: '2.41-12', fixed_version: '', target: 'host', container_names: [], stack_name: '', scope: 'host' }),
  finding(4, 'low', { package: 'markdown-lite', installed_version: '0.12.3', fixed_version: '0.12.4', waiver: lapsed }),
]

const waivers: Waiver[] = [
  { cve_id: 'CVE-2099-0002', image: 'demo/recipes', stack: '', reason: waiver.reason, expires_at: waiver.expires_at, expired: false, match_count: 1 },
  { cve_id: 'CVE-2099-0004', image: '', stack: 'photos', reason: lapsed.reason, expires_at: lapsed.expires_at, expired: true, match_count: 1 },
]

function targets(of: Vulnerability[]) {
  return [
    scanned('demo/notes:3.1.0', of, { container_names: ['notes-web'], stack_name: 'notes' }),
    scanned('demo/photos:2.4.1', of, { container_names: ['photos-web', 'photos-worker'], stack_name: 'photos' }),
    scanned('demo/recipes:0.9.6', of, { container_names: ['recipes-web'], stack_name: 'recipes' }),
    scanned('demo/traefik:3.8.1', of, { container_names: ['traefik'], stack_name: 'traefik', scope: 'platform' }),
    scanned('host', of, { scope: 'host' }),
  ]
}

class Server extends TestServer {
  posture: SecurityPosture = posture(findings, targets(findings), { waivers })
  containers: Container[] = [
    container('notes-web', 'notes', { image: 'demo/notes:3.1.0' }),
    container('photos-web', 'photos', { image: 'demo/photos:2.4.1' }),
    container('photos-worker', 'photos', { image: 'demo/photos:2.4.1', service: 'worker' }),
    container('recipes-web', 'recipes', { image: 'demo/recipes:0.9.6' }),
    container('traefik', 'traefik', { image: 'demo/traefik:3.8.1', service: 'traefik', group: 'platform', scope: 'platform', role: 'ingress' }),
  ]
  imageUpdates: ImageUpdate[] = [imageUpdate('photos', '2.4.1', '2.5.0', { container_names: ['photos-web'] }), imageUpdate('notes', '3.1.0', null)]
  updates: UpdatesStatus = {
    status: 'ready',
    message: '',
    updates: [
      { package: 'openssl', current_version: '3.5.4-1', candidate_version: '3.5.4-2', security: true, origin: 'Debian-Security' },
      { package: 'tzdata', current_version: '2026a', candidate_version: '2026b', security: false, origin: 'Debian' },
    ],
    total_count: 2,
    security_count: 1,
    held_back_count: 0,
    reboot_required: false,
    last_checked_at: at,
    schedule: { updates: 'Daily at 06:00', reboot: '' },
  }
  /** While set, the host does not answer the request for a scan. */
  gate?: Promise<void>
  refusal?: string

  override answer(request: string): Response | Promise<Response> {
    switch (request) {
      case 'GET /api/v1/admin/containers':
        return Response.json({ docker_available: true, containers: this.containers, observed_at: at })
      case 'GET /api/v1/admin/posture':
        return Response.json(this.posture)
      case 'GET /api/v1/admin/image-updates':
        return Response.json({ enabled: true, docker_available: true, updates: this.imageUpdates, observed_at: at })
      case 'GET /api/v1/admin/hardening':
        return Response.json({ docker_available: true, containers: [], observed_at: at })
      case 'GET /api/v1/admin/updates':
        return Response.json(this.updates)
      case 'GET /api/v1/admin/runs?limit=100':
        return Response.json({ runs: Object.values(this.runs) })
      case scan: {
        if (this.refusal) return Response.json({ title: 'Conflict', status: 409, detail: this.refusal }, { status: 409 })
        const accept = () => Response.json(this.start('7', 'security.scan', 'Scan images for vulnerabilities'), { status: 202 })
        return this.gate ? this.gate.then(accept) : accept()
      }
      case patch:
        return this.startProtected(this.start('8', 'updates.apply', 'Apply host updates'))
      case 'GET /api/v1/admin/stacks/photos/image-update?service=web&tag=2.5.0':
        return Response.json({ stack: 'photos', service: 'web', path: 'stacks/photos/compose.yaml', line: 3, current_image: 'demo/photos:2.4.1', proposed_image: 'demo/photos:2.5.0', commit_sha: sha, has_remote: true })
      case 'POST /api/v1/admin/stacks/photos/image-update':
        return this.startProtected(this.start('9', 'image.update', 'Update web of photos to 2.5.0'))
    }
    return super.answer(request)
  }
}

let server: Server

beforeEach(() => {
  server = new Server()
  server.install('/admin/security')
  vi.stubGlobal('EventSource', FakeEventSource)
})

function open(address?: string) {
  if (address) window.history.replaceState(null, '', address)
  render(
    <AccountContext value={{ user, launcher, switchRole: vi.fn(), signOut: vi.fn() }}>
      <LiveProvider admin>
        <SecurityPage />
      </LiveProvider>
    </AccountContext>,
  )
}

const tab = (name: RegExp) => screen.getByRole('tab', { name })
const group = (name: string) => within(screen.getByRole('group', { name }))
const ids = () => screen.queryAllByText(/^CVE-2099-\d+$/).map((element) => element.textContent)
const target = async (name: string) => within(await screen.findByRole('region', { name }))
/** Waits for the findings, and returns the names of the targets that show some. */
const shown = async () => {
  await screen.findAllByRole('table')
  return screen.getAllByRole('table').map((table) => table.getAttribute('aria-label')?.replace('Vulnerabilities of ', ''))
}

describe('Scopes', () => {
  it('counts the open findings of each scope, and shows one scope at a time', async () => {
    open()
    expect(within(screen.getByRole('tablist', { name: 'Scope of Security' })).getAllByRole('tab')).toHaveLength(4)
    await waitFor(() => expect(tab(/^All/).textContent).toBe('All5 open findings'))
    expect(tab(/^Host \(OS\)/).textContent).toBe('Host (OS)2 open findings')
    expect(tab(/^Platform/).textContent).toBe('Platform1 open findings')
    // The waived finding of Recipes is not open, and the one of Photos with an expired waiver is.
    expect(tab(/^Apps/).textContent).toBe('Apps2 open findings')
    expect(await shown()).toEqual(['photos-web, photos-worker', 'recipes-web', 'Traefik', 'Host OS'])

    fireEvent.click(tab(/^Host/))
    expect(tab(/^Host/).getAttribute('aria-selected')).toBe('true')
    expect(window.location.search).toBe('?scope=host')
    expect(await shown()).toEqual(['Host OS'])
    expect(ids()).toEqual(['CVE-2099-0101', 'CVE-2099-0102'])

    fireEvent.click(tab(/^Platform/))
    expect(await shown()).toEqual(['Traefik'])
    expect((await target('Traefik')).getByText('Platform · traefik')).toBeTruthy()

    fireEvent.click(tab(/^Apps/))
    expect(window.location.search).toBe('?scope=app')
    expect(await shown()).toEqual(['photos-web, photos-worker', 'recipes-web'])
    expect((await target('photos-web, photos-worker')).getByText('App · Photos')).toBeTruthy()

    fireEvent.click(tab(/^All/))
    expect(window.location.search).toBe('')
  })

  it('opens the scope that the address names, and all of them for a name that it does not know', async () => {
    open('/admin/security?scope=platform')
    expect(tab(/^Platform/).getAttribute('aria-selected')).toBe('true')
    expect(await shown()).toEqual(['Traefik'])
  })

  it.each(['other', '../host'])('shows everything for the scope %s', (scope) => {
    open(`/admin/security?scope=${encodeURIComponent(scope)}`)
    expect(tab(/^All/).getAttribute('aria-selected')).toBe('true')
  })

  it('moves between the scopes with the arrow keys', () => {
    open()
    fireEvent.keyDown(tab(/^All/), { key: 'ArrowRight' })
    expect(document.activeElement).toBe(tab(/^Host/))
    expect(tab(/^Host/).tabIndex).toBe(0)
    expect(tab(/^All/).tabIndex).toBe(-1)
    fireEvent.keyDown(tab(/^Host/), { key: 'End' })
    expect(tab(/^Apps/).getAttribute('aria-selected')).toBe('true')
  })
})

describe('Filters', () => {
  it('counts what can be fixed, cannot yet, and is waived, and filters by each', async () => {
    open()
    await shown()
    const fix = group('Findings by fix')
    expect(fix.getAllByRole('button').map((button) => button.getAttribute('aria-label'))).toEqual(['Fixable: 4', 'Unfixable: 1', 'Waived: 1'])

    fireEvent.click(fix.getByRole('button', { name: 'Unfixable: 1' }))
    expect(fix.getByRole('button', { name: 'Unfixable: 1' }).getAttribute('aria-pressed')).toBe('true')
    expect(ids()).toEqual(['CVE-2099-0102'])
    expect(screen.getByText('1 of 6 findings')).toBeTruthy()

    fireEvent.click(fix.getByRole('button', { name: 'Waived: 1' }))
    expect(ids()).toEqual(['CVE-2099-0002'])
    fireEvent.click(fix.getByRole('button', { name: 'Fixable: 4' }))
    expect(ids()).toEqual(['CVE-2099-0001', 'CVE-2099-0004', 'CVE-2099-0003', 'CVE-2099-0101'])
    // Selecting it again removes the filter.
    fireEvent.click(fix.getByRole('button', { name: 'Fixable: 4' }))
    expect(ids()).toHaveLength(6)
  })

  it('counts within the scope', async () => {
    open('/admin/security?scope=host')
    await shown()
    expect(group('Findings by fix').getAllByRole('button').map((button) => button.getAttribute('aria-label'))).toEqual(['Fixable: 1', 'Unfixable: 1', 'Waived: 0'])
    expect(group('Filter by severity').getAllByRole('button').map((button) => button.textContent)).toEqual(['All 2', 'Critical 0', 'High 1', 'Medium 1', 'Low 0'])
  })

  it('filters by severity, together with the other filters', async () => {
    open()
    await shown()
    const severity = group('Filter by severity')
    expect(severity.getAllByRole('button').map((button) => button.textContent)).toEqual(['All 6', 'Critical 0', 'High 2', 'Medium 3', 'Low 1'])
    fireEvent.click(severity.getByRole('button', { name: 'High 2' }))
    expect(ids()).toEqual(['CVE-2099-0001', 'CVE-2099-0101'])
    fireEvent.click(severity.getByRole('button', { name: 'Medium 3' }))
    fireEvent.click(group('Findings by fix').getByRole('button', { name: 'Fixable: 4' }))
    expect(ids()).toEqual(['CVE-2099-0003'])
    fireEvent.click(severity.getByRole('button', { name: 'Critical 0' }))
    expect(screen.getByText('Nothing matches the filter.')).toBeTruthy()
    expect(screen.queryByRole('table')).toBeNull()
  })

  it('searches CVEs, packages, and containers', async () => {
    open()
    await shown()
    const field = screen.getByRole('searchbox', { name: 'Filter' })
    fireEvent.change(field, { target: { value: ' OpenSSL ' } })
    expect(ids()).toEqual(['CVE-2099-0101'])
    fireEvent.change(field, { target: { value: 'recipes-web' } })
    expect(ids()).toEqual(['CVE-2099-0002'])
    fireEvent.change(field, { target: { value: 'cve-2099-0003' } })
    expect(await shown()).toEqual(['Traefik'])
    // Targets without findings are of no interest to somebody who looks for one.
    expect(screen.queryByRole('button', { name: /^Without findings/ })).toBeNull()
  })
})

describe('Findings', () => {
  it('shows what each one is, what fixes it, and why it is accepted', async () => {
    open()
    const photos = await target('photos-web, photos-worker')
    const [, first, second] = within(photos.getByRole('table', { name: 'Vulnerabilities of photos-web, photos-worker' })).getAllByRole('row')
    expect(first?.textContent).toContain('CVE-2099-0001')
    expect(first?.textContent).toContain('Title of CVE-2099-0001')
    expect(within(first as HTMLElement).getByText('High')).toBeTruthy()
    expect(within(first as HTMLElement).getByText('libimage')).toBeTruthy()
    expect(within(first as HTMLElement).getByText('2.4.0')).toBeTruthy()
    expect(within(first as HTMLElement).getByText('2.4.1')).toBeTruthy()
    expect(within(first as HTMLElement).getByText('Fixable')).toBeTruthy()
    // A waiver that has expired no longer covers the finding.
    expect(within(second as HTMLElement).getByText('Fixable')).toBeTruthy()
    expect(second?.textContent).toContain('Waiver expired · expired 24 Dec 2026 · Accepted until the next maintenance window.')

    const recipes = await target('recipes-web')
    expect(recipes.getByText('Waived')).toBeTruthy()
    expect(recipes.getByText('Waived · expires 13 Feb 2027 · Only reachable by family members who are signed in.')).toBeTruthy()
    expect(recipes.getByText('no fix yet')).toBeTruthy()
    expect(recipes.getByRole('button', { name: 'View CVEs of recipes-web: Clean · 1 waived' })).toBeTruthy()

    const host = await target('Host OS')
    expect(host.getByText('No fix yet')).toBeTruthy()
    expect(host.getByText('1 High · 1 fixable')).toBeTruthy()
    // The host is scanned with everything else, and patched with apt.
    expect(host.queryByRole('button', { name: /Scan/ })).toBeNull()
    expect(host.queryByRole('button', { name: /Update image/ })).toBeNull()
  })

  it('keeps targets without findings and the waivers behind a line each', async () => {
    open()
    await shown()
    const clean = screen.getByRole('button', { name: 'Without findings — 1 target' })
    expect(clean.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByText('notes-web')).toBeNull()
    fireEvent.click(clean)
    expect(within(screen.getByRole('list', { name: 'Targets without findings' })).getByText('notes-web')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'View CVEs of notes-web: Clean' })).toBeTruthy()

    const accepted = screen.getByRole('button', { name: 'CVE waivers — 1 active · 1 expired' })
    expect(accepted.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(accepted)
    const [active, expired] = within(screen.getByRole('list', { name: 'CVE waivers' })).getAllByRole('listitem').map((item) => item.textContent)
    expect(active).toContain('CVE-2099-0002Activeexpires 13 Feb 2027 · image demo/recipes · 1 finding')
    expect(active).toContain(waiver.reason)
    expect(expired).toContain('CVE-2099-0004Expiredexpired 24 Dec 2026 · stack photos · 1 finding')
    expect(screen.getByText(/Change them with a commit/)).toBeTruthy()
  })

  it('does not count a target that was never scanned with success among those without findings', async () => {
    const unknown = scanned('demo/budget:1.4.2', findings, { container_names: ['budget-web'], stack_name: 'budget', last_scanned_at: null, failed: true })
    server.posture = posture(findings, [...targets(findings), unknown], { waivers })
    open()
    await shown()
    expect(screen.getByRole('button', { name: 'Without findings — 1 target' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Not scanned — 1 target' }))
    const list = within(screen.getByRole('list', { name: 'Targets not scanned' }))
    expect(list.getByText('budget-web')).toBeTruthy()
    expect(list.getByText('Scan failed')).toBeTruthy()
    expect(list.getByRole('button', { name: 'Scan budget-web' })).toBeTruthy()
  })

  it('does not call a target clean whose findings the long list of the scan leaves out', async () => {
    const counts = { critical: 0, high: 0, medium: 0, low: 3, unknown: 0 }
    const images = targets(findings).map((image) => (image.image === 'demo/notes:3.1.0' ? { ...image, counts } : image))
    const state = posture(findings, images, { waivers })
    server.posture = { ...state, last_scan: state.last_scan && { ...state.last_scan, counts: { ...state.last_scan.counts, low: state.last_scan.counts.low + 3 } } }
    open('/admin/security?cves=notes-web')
    const drawer = within(await screen.findByRole('dialog', { name: 'CVEs of notes-web' }))
    expect(await drawer.findByText(/those of this image are not among them/)).toBeTruthy()
    expect(drawer.queryByText(/found no known vulnerabilities/)).toBeNull()
    fireEvent.click(drawer.getAllByRole('button', { name: 'Close' })[0] as HTMLElement)
    expect(screen.queryByRole('button', { name: /^Without findings/ })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'With findings that are not listed — 1 target' }))
    expect(within(screen.getByRole('list', { name: 'Targets with findings that are not listed' })).getByRole('button', { name: 'View CVEs of notes-web: 3 Low' })).toBeTruthy()
  })

  it('explains a waivers.yaml that cannot be used', async () => {
    server.posture = posture(findings, targets(findings), { waivers: [], waivers_message: 'waivers.yaml: entry 2 has no reason.' })
    open()
    await shown()
    fireEvent.click(screen.getByRole('button', { name: 'CVE waivers — waivers.yaml cannot be used' }))
    expect(screen.getByRole('alert').textContent).toBe('waivers.yaml: entry 2 has no reason.')
  })

  it('shows many findings of a target bit by bit', async () => {
    const many = Array.from({ length: 8 }, (_, index) => finding(index + 1, 'medium'))
    server.posture = posture(many, targets(many))
    open()
    await shown()
    expect(ids()).toHaveLength(5)
    fireEvent.click(screen.getByRole('button', { name: 'Show all 8' }))
    expect(ids()).toHaveLength(8)
    fireEvent.click(screen.getByRole('button', { name: 'Show fewer' }))
    expect(ids()).toHaveLength(5)
  })

  it('tells that the list leaves out findings if there are too many', async () => {
    const scan = posture(findings, targets(findings)).last_scan
    server.posture = posture(findings, targets(findings), { last_scan: scan && { ...scan, counts: { ...scan.counts, low: 400 } } })
    open()
    expect(await screen.findByText('The 6 most severe of 405')).toBeTruthy()
  })

  it.each<[string, Partial<SecurityPosture>, string]>([
    ['nothing was scanned yet', { last_scan: null }, 'Nothing has been scanned yet. Scan everything to see the known vulnerabilities of the host and of every image.'],
    ['the scanner is missing', { last_scan: null, scanner: { status: 'unavailable', message: 'Trivy is not installed.' } }, 'Trivy is not installed.'],
  ])('explains that %s', async (_name, values, text) => {
    server.posture = posture([], [], values)
    open()
    expect(await screen.findByText(text)).toBeTruthy()
    expect(screen.queryByRole('table')).toBeNull()
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Scan everything' }).disabled).toBe(values.scanner !== undefined)
  })

  it('says so if the last scan found nothing', async () => {
    server.posture = posture([], targets([]))
    open()
    expect(await screen.findByText('The last scan found no known vulnerabilities here.')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Without findings — 5 targets' })).toBeTruthy()
  })
})

describe('Scans', () => {
  it('scans one image: queued, scanning, then done with the new findings', async () => {
    let accept: () => void = () => undefined
    server.gate = new Promise((resolve) => (accept = resolve))
    open()
    const photos = await target('photos-web, photos-worker')
    fireEvent.click(photos.getByRole('button', { name: 'Scan photos-web, photos-worker' }))

    const status = await photos.findByRole('status', { name: 'Scan of photos-web, photos-worker' })
    expect(status.dataset.phase).toBe('queued')
    expect(within(status).getByText('Queued')).toBeTruthy()
    expect(photos.getByRole<HTMLButtonElement>('button', { name: 'Scan photos-web, photos-worker' }).textContent).toBe('Queued…')
    expect(server.bodies).toEqual([{ image: 'demo/photos:2.4.1' }])
    // The host scans one selection at a time.
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Scan Traefik' }).disabled).toBe(true)
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Scan everything' }).disabled).toBe(true)

    accept()
    await waitFor(() => expect(status.dataset.phase).toBe('scanning'))
    expect(within(status).getByText('Scanning…')).toBeTruthy()
    expect(within(status).getByRole('timer', { name: 'Elapsed' })).toBeTruthy()
    expect(within(status).getByRole('progressbar', { name: 'Scan of photos-web, photos-worker in progress' })).toBeTruthy()
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Scan Traefik' }).disabled).toBe(true)

    // The update of the image has removed both findings.
    const left = findings.filter((item) => item.target !== 'demo/photos:2.4.1')
    server.posture = posture(left, targets(left), { waivers })
    server.finish('7', 'Found no vulnerabilities in 1 image')
    await waitFor(() => expect(status.dataset.phase).toBe('done'))
    expect(within(status).getByText('Done')).toBeTruthy()
    expect(within(status).getByText('Found no vulnerabilities in 1 image')).toBeTruthy()
    expect(within(status).queryByRole('progressbar')).toBeNull()
    await waitFor(() => expect(tab(/^Apps/).textContent).toBe('Apps'))
    expect(screen.getByRole('button', { name: 'Without findings — 2 targets' })).toBeTruthy()
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Scan Traefik' }).disabled).toBe(false)
    expect(server.requests.filter((request) => request === 'GET /api/v1/admin/posture')).toHaveLength(2)
  })

  it('shows the log of a scan on request', async () => {
    open()
    fireEvent.click((await target('Traefik')).getByRole('button', { name: 'Scan Traefik' }))
    const status = await screen.findByRole('status', { name: 'Scan of Traefik' })
    await waitFor(() => expect(status.dataset.phase).toBe('scanning'))
    expect(within(status).queryByRole('log')).toBeNull()
    fireEvent.click(within(status).getByRole('button', { name: 'Show log' }))
    expect(await within(status).findByText('Log of 7')).toBeTruthy()
    expect(server.bodies).toEqual([{ image: 'demo/traefik:3.8.1' }])
  })

  it('reports a scan that failed', async () => {
    open()
    fireEvent.click((await target('Traefik')).getByRole('button', { name: 'Scan Traefik' }))
    const status = await screen.findByRole('status', { name: 'Scan of Traefik' })
    await waitFor(() => expect(status.dataset.phase).toBe('scanning'))
    server.finish('7', 'The registry did not answer.', 'failed')
    await waitFor(() => expect(status.dataset.phase).toBe('failed'))
    expect(within(status).getByText('Failed')).toBeTruthy()
    expect(within(status).getByText('The registry did not answer.')).toBeTruthy()
  })

  it('explains why a scan did not start', async () => {
    server.refusal = 'Another scan is in progress.'
    open()
    fireEvent.click((await target('Traefik')).getByRole('button', { name: 'Scan Traefik' }))
    const status = await screen.findByRole('status', { name: 'Scan of Traefik' })
    await waitFor(() => expect(status.dataset.phase).toBe('failed'))
    expect(within(status).getByText('Another scan is in progress.')).toBeTruthy()
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Scan Traefik' }).disabled).toBe(false)
  })

  it('scans everything, and shows the run above the findings', async () => {
    let accept: () => void = () => undefined
    server.gate = new Promise((resolve) => (accept = resolve))
    open()
    await shown()
    fireEvent.click(screen.getByRole('button', { name: 'Scan everything' }))
    const queued = await screen.findByRole('region', { name: 'Run progress' })
    expect(queued.dataset.status).toBe('queued')
    expect(within(queued).getByText('Waiting for the host to accept the scan…')).toBeTruthy()
    // A scan of everything has no filter, so that it includes the host.
    expect(server.bodies).toEqual([])

    accept()
    await waitFor(() => expect(screen.getByRole('region', { name: 'Run progress' }).dataset.status).toBe('running'))
    const progress = within(screen.getByRole('region', { name: 'Run progress' }))
    expect(progress.getByText('Running')).toBeTruthy()
    expect(progress.getByRole('progressbar', { name: 'Scan images for vulnerabilities in progress' })).toBeTruthy()
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Scanning…' }).disabled).toBe(true)

    server.finish('7', 'Found 6 vulnerabilities in 5 targets')
    await waitFor(() => expect(screen.getByRole('region', { name: 'Run progress' }).dataset.status).toBe('succeeded'))
    expect(progress.getByText('Succeeded')).toBeTruthy()
    expect(progress.getByText('Found 6 vulnerabilities in 5 targets')).toBeTruthy()
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Scan everything' }).disabled).toBe(false)
  })

  it('shows a scan that somebody else has started', async () => {
    server.start('7', 'security.scan', 'Scan images for vulnerabilities')
    open()
    FakeEventSource.latest.send('connected', { roles: ['admin'] })
    const progress = await screen.findByRole('region', { name: 'Run progress' })
    await waitFor(() => expect(progress.dataset.status).toBe('running'))
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Scan everything' }).disabled).toBe(true)
    expect((await target('Traefik')).getByRole<HTMLButtonElement>('button', { name: 'Scan Traefik' }).disabled).toBe(true)
  })
})

describe('Actions on an image', () => {
  it('lists the CVEs of a container in a drawer that the address names', async () => {
    open()
    const photos = await target('photos-web, photos-worker')
    fireEvent.click(photos.getByRole('button', { name: 'View CVEs of photos-web: 1 High · 2 fixable' }))
    expect(window.location.search).toBe('?cves=photos-web')
    const drawer = within(await screen.findByRole('dialog', { name: 'CVEs of photos-web' }))
    expect(drawer.getAllByRole('listitem').map((item) => item.getAttribute('aria-label'))).toEqual(['CVE-2099-0001', 'CVE-2099-0004'])
    fireEvent.click(drawer.getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(window.location.search).toBe('')
  })

  it('reviews and applies the update of an image after a step-up', async () => {
    open()
    const photos = await target('photos-web, photos-worker')
    fireEvent.click(await photos.findByRole('button', { name: 'Update image of photos-web to 2.5.0' }))
    const drawer = within(await screen.findByRole('dialog', { name: 'Update image of photos-web' }))
    const change = within(await drawer.findByRole('group', { name: 'Image' }))
    expect(change.getByText(/demo\/photos:2\.4\.1/).textContent).toBe('− Current: image: demo/photos:2.4.1')
    expect(change.getByText(/demo\/photos:2\.5\.0/).textContent).toBe('+ Proposed: image: demo/photos:2.5.0')
    expect(server.changes()).toEqual([])

    // Before anything is sent, the review can be canceled.
    expect(drawer.getByRole('button', { name: 'Cancel' })).toBeTruthy()
    fireEvent.click(drawer.getByRole('button', { name: 'Update image' }))
    const modal = within(await screen.findByRole('dialog', { name: 'Confirm it’s you' }))
    expect(drawer.getByText('Waiting for you to confirm your identity…')).toBeTruthy()
    fireEvent.click(modal.getByRole('button', { name: 'Simulate passkey' }))
    await waitFor(() => expect(drawer.getByRole('region', { name: 'Run progress' }).dataset.status).toBe('running'))
    expect(server.bodies.at(-1)).toEqual({ service: 'web', tag: '2.5.0', commit_sha: sha })
    expect(drawer.getByRole<HTMLButtonElement>('button', { name: 'Updating…' }).disabled).toBe(true)
    // Closing the drawer does not stop the run, so no button says that it would.
    expect(drawer.queryByRole('button', { name: 'Cancel' })).toBeNull()

    // Once the image is in use, the registry has nothing newer. The drawer keeps what it has applied.
    server.imageUpdates = [imageUpdate('photos', '2.5.0', null, { container_names: ['photos-web'] })]
    server.finish('9', 'Updated photos/web to 2.5.0')
    expect(await drawer.findByText('Updated photos/web to 2.5.0')).toBeTruthy()
    expect(drawer.getByText('The stack runs the new image.')).toBeTruthy()
    expect(drawer.queryByRole('button', { name: 'Update image' })).toBeNull()
    await waitFor(() => expect(server.requests.filter((request) => request === 'GET /api/v1/admin/image-updates')).toHaveLength(2))
    expect(server.requests.filter((request) => request.includes('image-update?'))).toEqual(['GET /api/v1/admin/stacks/photos/image-update?service=web&tag=2.5.0'])
    // The button of the footer, next to the one that every drawer has.
    fireEvent.click(drawer.getAllByRole('button', { name: 'Close' }).at(-1) as HTMLElement)
    await waitFor(() => expect(screen.queryByRole('button', { name: /^Update image of photos-web/ })).toBeNull())
  })

  it('offers no update for an image that is up to date or that the repository does not define', async () => {
    server.imageUpdates = [imageUpdate('photos', '2.4.1', '2.5.0', { container_names: ['photos-web'], managed: false })]
    open()
    await shown()
    expect(screen.queryByRole('button', { name: /^Update image/ })).toBeNull()
  })
})

describe('Host OS patching', () => {
  const card = async () => within(await screen.findByRole('region', { name: 'Host OS updates' }))

  it('is part of all scopes that include the host', async () => {
    open()
    expect(await (await card()).findByText('1 security update pending')).toBeTruthy()
    fireEvent.click(tab(/^Host/))
    expect(await card()).toBeTruthy()
    fireEvent.click(tab(/^Apps/))
    expect(screen.queryByRole('region', { name: 'Host OS updates' })).toBeNull()
    fireEvent.click(tab(/^Platform/))
    expect(screen.queryByRole('region', { name: 'Host OS updates' })).toBeNull()
  })

  it('reviews what apt would install, and applies it after a step-up as a run', async () => {
    open('/admin/security?scope=host')
    const updates = await card()
    fireEvent.click(await updates.findByRole('button', { name: 'Review & patch host' }))
    const review = within(await screen.findByRole('dialog', { name: 'Review host updates' }))
    expect(within(review.getByRole('list', { name: 'Pending updates' })).getAllByRole('listitem').map((item) => item.textContent)).toEqual([
      'openssl3.5.4-1 →to 3.5.4-2Security',
      'tzdata2026a →to 2026b',
    ])
    expect(review.getByText(/Nothing changes until you apply/)).toBeTruthy()
    expect(server.changes()).toEqual([])

    fireEvent.click(review.getByRole('button', { name: 'Apply 2 updates' }))
    const modal = within(await screen.findByRole('dialog', { name: 'Confirm it’s you' }))
    expect(screen.queryByRole('dialog', { name: 'Review host updates' })).toBeNull()
    expect(updates.getByText('Waiting for you to confirm your identity…')).toBeTruthy()
    fireEvent.click(modal.getByRole('button', { name: 'Simulate passkey' }))

    const progress = () => updates.getByRole('region', { name: 'Run progress' })
    await waitFor(() => expect(progress().dataset.status).toBe('running'))
    expect(server.changes()).toEqual([patch, 'POST /api/v1/demo/step-up', patch])
    expect(updates.getByRole<HTMLButtonElement>('button', { name: 'Patching…' }).disabled).toBe(true)
    expect(await updates.findByText(/^Step-up active · 4:5\d$/)).toBeTruthy()

    server.updates = { ...server.updates, updates: [], total_count: 0, security_count: 0, reboot_required: true }
    server.finish('8', 'Updated 2 packages; a reboot is required')
    await waitFor(() => expect(progress().dataset.status).toBe('succeeded'))
    expect(await updates.findByText('Up to date')).toBeTruthy()
    expect(updates.getByText('Reboot required')).toBeTruthy()
  })

  it('downloads the package lists again on request if the last ones offer nothing', async () => {
    // Nodekeep only reads the lists that the host has. An apply is what downloads newer ones.
    server.updates = { ...server.updates, updates: [], total_count: 0, security_count: 0 }
    open('/admin/security?scope=host')
    const updates = await card()
    expect(await updates.findByText('Up to date')).toBeTruthy()
    fireEvent.click(updates.getByRole('button', { name: 'Review & patch host' }))
    const review = within(await screen.findByRole('dialog', { name: 'Review host updates' }))
    expect(review.getByText(/offer no updates\. Applying downloads them again/)).toBeTruthy()
    expect(review.getByText('No updates are pending.')).toBeTruthy()
    expect(server.changes()).toEqual([])
    fireEvent.click(review.getByRole('button', { name: 'Download lists & apply' }))
    expect(await screen.findByRole('dialog', { name: 'Confirm it’s you' })).toBeTruthy()
    expect(server.changes()).toEqual([patch])
  })

  it('reports a step-up that failed in the same window, until the user tries again', async () => {
    open('/admin/security?scope=host&step_up=failed')
    expect(await screen.findByText('Your identity was not confirmed, so nothing was changed.')).toBeTruthy()
    expect(window.location.search).toBe('?scope=host')
    fireEvent.click(await (await card()).findByRole('button', { name: 'Review & patch host' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Apply 2 updates' }))
    expect(await screen.findByRole('dialog', { name: 'Confirm it’s you' })).toBeTruthy()
    expect(screen.queryByText(/was not confirmed/)).toBeNull()
  })

  it('does nothing if the user cancels the step-up', async () => {
    open('/admin/security?scope=host')
    fireEvent.click(await (await card()).findByRole('button', { name: 'Review & patch host' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Apply 2 updates' }))
    fireEvent.click(within(await screen.findByRole('dialog', { name: 'Confirm it’s you' })).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Run progress' })).toBeNull())
    expect(server.changes()).toEqual([patch])
    expect((await card()).getByRole<HTMLButtonElement>('button', { name: 'Review & patch host' }).disabled).toBe(false)
  })
})
