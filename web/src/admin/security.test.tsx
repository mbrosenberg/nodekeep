import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { CurrentUser, Secret, SecretsStatus, SecurityPosture, Severity, Vulnerability } from '../api/client'
import { AccountContext } from '../lib/account'
import { STEP_UP_CHANNEL, thisWindow } from '../lib/stepUp'
import { AuditCard } from './history'
import { SecurityPage } from './SecurityPage'

const at = '2026-01-02T03:04:05Z'
const value = 'correct-horse-battery-staple'

function secret(scope: Secret['scope'], target: string, topic: string, keys: string[], values: Partial<Secret> = {}): Secret {
  return { path: `secret/${scope}/${target}/${topic}`, scope, target, topic, keys, version: 4, updated_at: at, referenced_by: [target], ...values }
}

function finding(number: number, severity: Severity, values: Partial<Vulnerability> = {}): Vulnerability {
  const id = `CVE-2099-${String(number).padStart(4, '0')}`
  return { id, package: 'libimage', installed_version: '2.4.0', fixed_version: '2.4.1', severity, target: 'demo/photos:2.4.1', title: `Title of ${id}`, ...values }
}

function posture(vulnerabilities: Vulnerability[], values: Partial<SecurityPosture> = {}): SecurityPosture {
  const number = (severity: Severity) => vulnerabilities.filter((item) => item.severity === severity).length
  const counts = { critical: number('critical'), high: number('high'), medium: number('medium'), low: number('low'), unknown: number('unknown') }
  return {
    scanner: { status: 'ready', message: '' },
    last_scan: { finished_at: at, target_count: 5, failed_target_count: 0, counts, vulnerabilities },
    certificate: {
      status: 'valid',
      subject: 'home.example.dev',
      dns_names: ['home.example.dev', '*.home.example.dev'],
      issuer: 'Example CA R1',
      expires_at: at,
      days_remaining: 61,
      message: '',
    },
    observed_at: at,
    ...values,
  }
}

const scanRun = { id: '7', kind: 'security.scan', title: 'Scan images', target: 'images', status: 'succeeded', actor: 'alex@example.com', started_at: at, finished_at: at, summary: 'Found nothing' }

/** Where the identity provider asks for the passkey. */
const provider = 'https://id.home.example.dev/authorize?prompt=login'

/** A server that asks for a step-up before each change, like the real one. */
class Server {
  secrets = [
    secret('apps', 'budget', 'db', ['DATABASE_URL', 'DB_PASSWORD']),
    secret('apps', 'docs', 'oidc', ['OIDC_CLIENT_ID', 'OIDC_CLIENT_SECRET'], { referenced_by: [] }),
    secret('platform', 'traefik', 'cloudflare', ['CF_DNS_API_TOKEN'], { referenced_by: null }),
  ]
  status: Partial<SecretsStatus> = {}
  posture = posture([finding(1, 'high'), finding(2, 'medium', { package: 'yaml-reader', fixed_version: '', target: 'demo/recipes:0.9.6' })])
  steppedUp = false
  /** Whether the identity provider can be reached when a step-up starts. */
  provider = true
  refusal?: string
  requests: string[] = []
  bodies: unknown[] = []

  me() {
    return { ...user('oidc'), ...(this.steppedUp && { step_up_valid_until: new Date(Date.now() + 299_000).toISOString() }) }
  }

  answer(method: string, path: string, body: unknown): Response {
    const [, scope, target, topic] = /^\/api\/v1\/admin\/secrets\/(\w+)\/([\w-]+)\/([\w-]+)$/.exec(path) ?? []
    if (scope && target && topic) {
      if (!this.steppedUp) {
        const detail = 'Confirm your identity with your passkey to continue.'
        return Response.json(
          { title: 'Forbidden', status: 403, detail, code: 'step_up_required', step_up_url: '/api/v1/auth/step-up', step_up_method: 'POST', window_seconds: 300 },
          { status: 403 },
        )
      }
      if (this.refusal) return Response.json({ title: 'Conflict', status: 409, detail: this.refusal }, { status: 409 })
      const known = this.secrets.find((item) => item.path === `secret/${scope}/${target}/${topic}`)
      this.secrets = this.secrets.filter((item) => item !== known)
      if (method === 'DELETE') return new Response(null, { status: 204 })
      const { values } = body as { values: Record<string, string> }
      const stored = secret(scope as Secret['scope'], target, topic, Object.keys(values).sort(), { version: (known?.version ?? 0) + 1 })
      this.secrets.push(stored)
      return Response.json(stored)
    }
    switch (`${method} ${path}`) {
      case 'GET /api/v1/me':
        return Response.json(this.me())
      case 'POST /api/v1/demo/step-up':
        this.steppedUp = true
        return Response.json(this.me())
      case 'POST /api/v1/auth/step-up?return_to=%2Fstep-up':
      case 'POST /api/v1/auth/step-up?return_to=%2Fadmin%2Fsecurity%3Ftab%3Dsecrets':
        if (!this.provider) return Response.json({ title: 'Service Unavailable', status: 503, detail: 'The identity provider cannot be reached.' }, { status: 503 })
        return Response.json({ redirect_url: `${provider}&return_to=${new URLSearchParams(path.split('?')[1]).get('return_to')}` })
      case 'GET /api/v1/auth/step-up':
        return Response.json({ title: 'Method Not Allowed', status: 405 }, { status: 405 })
      case 'GET /api/v1/admin/posture':
        return Response.json(this.posture)
      case 'POST /api/v1/admin/posture/scan':
        if (this.refusal) return Response.json({ title: 'Conflict', status: 409, detail: this.refusal }, { status: 409 })
        return Response.json(scanRun, { status: 202 })
      case 'GET /api/v1/admin/runs/7':
        return Response.json(scanRun)
      case 'GET /api/v1/admin/runs/7/logs?after=0':
      case 'GET /api/v1/admin/runs/7/logs':
        return Response.json({ run_id: '7', lines: [{ sequence: 1, timestamp: at, level: 'info', message: 'Scanning demo/photos:2.4.1' }] })
      case 'GET /api/v1/admin/secrets':
        return Response.json({ secrets: this.secrets, observed_at: at })
      case 'GET /api/v1/admin/secrets/status':
        return Response.json({
          configured: true,
          reachable: true,
          initialized: true,
          sealed: false,
          version: '2.7.4',
          mount: 'secret',
          secret_count: this.secrets.length,
          message: '',
          observed_at: at,
          ...this.status,
        })
    }
    return Response.json({ detail: 'No data.' }, { status: 503 })
  }

  changes(): string[] {
    return this.requests.filter((request) => !request.startsWith('GET'))
  }
}

function user(method: 'oidc' | 'demo'): CurrentUser {
  return { id: 'admin', displayName: 'Alex', roles: ['admin'], authentication: { method, passkey: true, authenticatedAt: at, stepUp: { active: false } } }
}

let server: Server

beforeEach(() => {
  server = new Server()
  window.history.replaceState(null, '', '/admin/security?tab=secrets')
  vi.stubGlobal(
    'fetch',
    vi.fn((path: string, init?: RequestInit) => {
      const method = init?.method ?? 'GET'
      const body: unknown = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined
      server.requests.push(`${method} ${path}`)
      if (body) server.bodies.push(body)
      return Promise.resolve(server.answer(method, path, body))
    }),
  )
})

function open(method: 'oidc' | 'demo' = 'demo', query = '') {
  render(
    <AccountContext value={{ user: user(method), switchRole: vi.fn(), signOut: vi.fn() }}>
      <SecurityPage query={query} />
    </AccountContext>,
  )
}

const dialog = async (name: string) => within(await screen.findByRole('dialog', { name }))
const click = (scope: { getByRole: typeof screen.getByRole }, name: string) => fireEvent.click(scope.getByRole('button', { name }))
const type = (field: HTMLElement, text: string) => fireEvent.change(field, { target: { value: text } })
const paths = () => within(screen.getByRole('region', { name: 'Secrets' })).queryAllByText(/^secret\//).map((element) => element.textContent)

/** Opens the drawer for the secret of Budget and enters new values. */
async function updateBudget() {
  fireEvent.click(await screen.findByRole('button', { name: 'Update secret/apps/budget/db' }))
  const drawer = await dialog('Update secret')
  type(drawer.getByLabelText('Value of DATABASE_URL'), 'postgres://db.example.net/budget')
  type(drawer.getByLabelText('Value of DB_PASSWORD'), value)
  return drawer
}

describe('Parts of Security', () => {
  const tab = (name: RegExp) => screen.getByRole('tab', { name })

  it('leads to the secrets with one click', async () => {
    window.history.replaceState(null, '', '/admin/security')
    open()
    expect(within(screen.getByRole('tablist', { name: 'Parts of Security' })).getAllByRole('tab')).toHaveLength(2)
    await waitFor(() => expect(tab(/^Posture/).textContent).toBe('Posture1 critical or high'))
    await waitFor(() => expect(tab(/^Secrets/).textContent).toBe('Secrets3'))
    expect(tab(/^Posture/).getAttribute('aria-selected')).toBe('true')
    expect(await screen.findByRole('region', { name: 'Vulnerabilities' })).toBeTruthy()
    expect(screen.queryByRole('region', { name: 'OpenBao' })).toBeNull()

    fireEvent.click(tab(/^Secrets/))
    expect(tab(/^Secrets/).getAttribute('aria-selected')).toBe('true')
    expect(screen.getByRole('tabpanel', { name: /^Secrets/ })).toBeTruthy()
    expect(screen.getByRole('region', { name: 'OpenBao' })).toBeTruthy()
    expect(screen.queryByRole('region', { name: 'Vulnerabilities' })).toBeNull()
    expect(window.location.search).toBe('?tab=secrets')
    fireEvent.click(tab(/^Posture/))
    expect(window.location.search).toBe('')
  })

  it('moves between them with the arrow keys', () => {
    open()
    fireEvent.keyDown(tab(/^Secrets/), { key: 'ArrowRight' })
    expect(document.activeElement).toBe(tab(/^Posture/))
    expect(tab(/^Posture/).tabIndex).toBe(0)
    expect(tab(/^Secrets/).tabIndex).toBe(-1)
    fireEvent.keyDown(tab(/^Posture/), { key: 'End' })
    expect(tab(/^Secrets/).getAttribute('aria-selected')).toBe('true')
  })

  it('shows the posture if the address names no part that exists', () => {
    window.history.replaceState(null, '', '/admin/security?tab=other')
    open()
    expect(tab(/^Posture/).getAttribute('aria-selected')).toBe('true')
  })
})

describe('Security', () => {
  it('shows the state of OpenBao and the secrets without values', async () => {
    open()
    const bar = within(await screen.findByRole('region', { name: 'OpenBao' }))
    expect(bar.getByText('OpenBao unsealed')).toBeTruthy()
    expect(bar.getByText('Version 2.7.4 · 3 secrets · Mounted at secret/')).toBeTruthy()
    expect(bar.getByText('Step-up required for changes')).toBeTruthy()
    await waitFor(() => expect(paths()).toHaveLength(3))
    expect(screen.getByText('DB_PASSWORD')).toBeTruthy()
    expect(screen.getByText('budget')).toBeTruthy()
    expect(screen.getByText('No stack')).toBeTruthy()
    expect(screen.getByText('Unknown')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Platform 1' }))
    expect(paths()).toEqual(['secret/platform/traefik/cloudflare'])
    fireEvent.click(screen.getByRole('button', { name: 'Apps 2' }))
    expect(paths()).toEqual(['secret/apps/budget/db', 'secret/apps/docs/oidc'])
  })

  it('searches paths, keys, and stacks', async () => {
    open('demo', 'oidc_client')
    await waitFor(() => expect(paths()).toEqual(['secret/apps/docs/oidc']))
  })

  it.each<[string, Partial<SecretsStatus>, string]>([
    ['sealed', { sealed: true, secret_count: null, message: 'OpenBao is sealed.' }, 'OpenBao is sealed.'],
    ['unreachable', { reachable: false, secret_count: null, message: 'OpenBao cannot be reached.' }, 'OpenBao cannot be reached.'],
    ['not set up', { configured: false, reachable: false, secret_count: null }, '--openbao-addr'],
  ])('offers no changes if OpenBao is %s', async (_name, status, text) => {
    server.status = status
    open()
    expect(await screen.findByText(text)).toBeTruthy()
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Add secret' }).disabled).toBe(true)
    expect(screen.queryByRole('region', { name: 'Secrets' })).toBeNull()
    expect(server.requests).not.toContain('GET /api/v1/admin/secrets')
  })
})

describe('Posture', () => {
  const card = async (name: string) => within(await screen.findByRole('region', { name }))
  const ids = () => screen.queryAllByText(/^CVE-/).map((element) => element.textContent)
  beforeEach(() => window.history.replaceState(null, '', '/admin/security'))

  it('shows the last scan and the certificate', async () => {
    open()
    expect(await screen.findByText('Scanner ready')).toBeTruthy()
    const counts = within(await screen.findByRole('group', { name: 'Findings by severity' })).getAllByRole('button').map((element) => element.textContent)
    expect(counts).toEqual(['Critical 0', 'High 1', 'Medium 1', 'Low 0'])
    expect(screen.getByText(/^5 images scanned/)).toBeTruthy()

    const certificate = await card('TLS certificate')
    expect(certificate.getByText('Valid')).toBeTruthy()
    expect(certificate.getByText('61 days left')).toBeTruthy()
    expect(certificate.getByText('Example CA R1')).toBeTruthy()
  })

  it('filters the findings by severity', async () => {
    open()
    const table = await card('Vulnerabilities')
    // The minor findings are one click away.
    expect(table.getByRole('button', { name: 'Critical & High 1' }).getAttribute('aria-pressed')).toBe('true')
    expect(ids()).toEqual(['CVE-2099-0001'])
    click(table, 'Medium 1')
    expect(ids()).toEqual(['CVE-2099-0002'])
    expect(table.getByText('no fix yet')).toBeTruthy()
    click(table, 'Critical 0')
    expect(table.getByText('Nothing matches the filter.')).toBeTruthy()
    click(table, 'All 2')
    expect(ids()).toHaveLength(2)
  })

  it('shows all findings if none is critical or high', async () => {
    server.posture = posture([finding(1, 'medium'), finding(2, 'low')])
    open()
    const table = await card('Vulnerabilities')
    expect(ids()).toHaveLength(2)
    expect(table.getByRole('button', { name: 'All 2' }).getAttribute('aria-pressed')).toBe('true')
    expect(table.queryByRole('button', { name: /^Critical & High/ })).toBeNull()
    expect(within(screen.getByRole('tab', { name: 'Posture' })).queryByText(/\d/)).toBeNull()
  })

  it('filters the findings with the numbers above them', async () => {
    server.posture = posture([finding(1, 'critical'), finding(2, 'high'), finding(3, 'low')])
    open()
    const numbers = within(await screen.findByRole('group', { name: 'Findings by severity' }))
    const pressed = () => numbers.getAllByRole('button').filter((button) => button.getAttribute('aria-pressed') === 'true').map((button) => button.textContent)
    expect(pressed()).toEqual([])
    expect(ids()).toEqual(['CVE-2099-0001', 'CVE-2099-0002'])
    click(numbers, 'Low 1')
    expect(pressed()).toEqual(['Low 1'])
    expect(ids()).toEqual(['CVE-2099-0003'])
    // The buttons of the table show the same choice.
    const table = await card('Vulnerabilities')
    expect(table.getByRole('button', { name: 'Low 1' }).getAttribute('aria-pressed')).toBe('true')
    click(numbers, 'Critical 1')
    expect(ids()).toEqual(['CVE-2099-0001'])
    click(numbers, 'Critical 1')
    expect(pressed()).toEqual([])
    expect(ids()).toEqual(['CVE-2099-0001', 'CVE-2099-0002'])
  })

  it('filters the findings by image', async () => {
    server.posture = posture([finding(1, 'high'), finding(2, 'low'), finding(3, 'medium', { target: 'demo/recipes:0.9.6' }), finding(4, 'high', { target: 'demo/budget:1.0.0' })])
    open()
    const table = await card('Vulnerabilities')
    const images = table.getByRole<HTMLSelectElement>('combobox', { name: 'Image' })
    expect([...images.options].map((option) => option.text)).toEqual(['All images', 'demo/budget:1.0.0', 'demo/photos:2.4.1', 'demo/recipes:0.9.6'])
    type(images, 'demo/photos:2.4.1')
    expect(ids()).toEqual(['CVE-2099-0001'])
    click(table, 'All 2')
    expect(ids()).toEqual(['CVE-2099-0001', 'CVE-2099-0002'])
    type(images, 'demo/budget:1.0.0')
    expect(ids()).toEqual(['CVE-2099-0004'])
    type(images, '')
    expect(ids()).toHaveLength(4)
  })

  it('shows the minor findings of an image that has no others', async () => {
    open()
    const table = await card('Vulnerabilities')
    type(table.getByRole('combobox', { name: 'Image' }), 'demo/recipes:0.9.6')
    expect(ids()).toEqual(['CVE-2099-0002'])
  })

  it('searches the findings of all severities', async () => {
    open('demo', 'recipes')
    await waitFor(() => expect(ids()).toEqual(['CVE-2099-0002']))
  })

  it('shows many findings bit by bit', async () => {
    server.posture = posture(Array.from({ length: 140 }, (_, index) => finding(index + 1, 'low')))
    open()
    const table = await card('Vulnerabilities')
    expect(ids()).toHaveLength(25)
    click(table, 'Show more (115)')
    expect(ids()).toHaveLength(125)
    click(table, 'Show more (15)')
    expect(ids()).toHaveLength(140)
  })

  it('starts a scan and shows its log', async () => {
    open()
    await screen.findByText('Scanner ready')
    click(screen, 'Scan now')
    const progress = await card('Run progress')
    expect(await progress.findByText('Scanning demo/photos:2.4.1')).toBeTruthy()
    expect(server.changes()).toEqual(['POST /api/v1/admin/posture/scan'])
  })

  it('explains why a scan did not start', async () => {
    server.refusal = 'A scan is running already.'
    open()
    await screen.findByText('Scanner ready')
    click(screen, 'Scan now')
    expect(await screen.findByText('A scan is running already.')).toBeTruthy()
  })

  it('explains a missing scanner and certificate', async () => {
    const certificate: SecurityPosture['certificate'] = { status: 'not_configured', subject: '', dns_names: [], issuer: '', expires_at: null, days_remaining: null, message: '' }
    server.posture = posture([], { scanner: { status: 'unavailable', message: 'Trivy is not installed.' }, last_scan: null, certificate })
    open()
    expect(await screen.findByText('Trivy is not installed.')).toBeTruthy()
    expect(screen.getByText('No image has been scanned yet.')).toBeTruthy()
    expect(screen.getByText('--certificate-file')).toBeTruthy()
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Scan now' }).disabled).toBe(true)
    expect(screen.queryByRole('region', { name: 'Vulnerabilities' })).toBeNull()
  })

  it('warns about an expired certificate', async () => {
    server.posture.certificate = { ...server.posture.certificate, status: 'expired', days_remaining: -2 }
    open()
    expect(await screen.findByText('Expired')).toBeTruthy()
    expect(screen.getByText('No longer valid')).toBeTruthy()
  })
})

describe('Secret editor', () => {
  it('adds a secret after a simulated step-up and repeats the request by itself', async () => {
    open()
    fireEvent.click(await screen.findByRole('button', { name: 'Add secret' }))
    const drawer = await dialog('Add secret')
    expect(drawer.getByText(/write-only/)).toBeTruthy()
    type(drawer.getByLabelText('App'), 'notes')
    type(drawer.getByLabelText('Topic'), 'smtp')
    expect(drawer.getByText('secret/apps/notes/smtp')).toBeTruthy()
    type(drawer.getByLabelText('Name of key 1'), 'smtp_password')
    const field = drawer.getByLabelText<HTMLInputElement>('Value of SMTP_PASSWORD')
    expect(field.type).toBe('password')
    type(field, value)
    click(drawer, 'Save secret')

    const modal = await dialog('Confirm it’s you')
    expect(modal.getByText(/within the last 5 minutes/)).toBeTruthy()
    expect(server.changes()).toEqual(['PUT /api/v1/admin/secrets/apps/notes/smtp'])
    click(modal, 'Simulate passkey')

    expect(await screen.findByText('Saved secret/apps/notes/smtp as version 1.')).toBeTruthy()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(server.changes()).toEqual(['PUT /api/v1/admin/secrets/apps/notes/smtp', 'POST /api/v1/demo/step-up', 'PUT /api/v1/admin/secrets/apps/notes/smtp'])
    expect(server.bodies.at(-1)).toEqual({ values: { SMTP_PASSWORD: value }, expected_version: 0 })
    await waitFor(() => expect(paths()).toContain('secret/apps/notes/smtp'))
    expect(await screen.findByText(/4 secrets/)).toBeTruthy()
    expect(await screen.findByText(/^Step-up active · 4:5\d$/)).toBeTruthy()
    expect(document.body.innerHTML).not.toContain(value)
  })

  it('starts an update with the known keys and no values', async () => {
    server.steppedUp = true
    open()
    fireEvent.click(await screen.findByRole('button', { name: 'Update secret/apps/budget/db' }))
    const drawer = await dialog('Update secret')
    expect(drawer.getByLabelText<HTMLInputElement>('Name of key 1').value).toBe('DATABASE_URL')
    expect(drawer.getByLabelText<HTMLInputElement>('Value of DATABASE_URL').value).toBe('')

    click(drawer, 'Save secret')
    expect(drawer.getByText('Enter a value for DATABASE_URL, or remove the key.')).toBeTruthy()
    expect(server.changes()).toEqual([])

    click(drawer, 'Remove DATABASE_URL')
    type(drawer.getByLabelText('Value of DB_PASSWORD'), value)
    click(drawer, 'Add key')
    type(drawer.getByLabelText('Name of key 2'), 'DB_USER')
    type(drawer.getByLabelText('Value of DB_USER'), 'budget')
    click(drawer, 'Save secret')
    expect(await screen.findByText('Saved secret/apps/budget/db as version 5.')).toBeTruthy()
    expect(server.bodies).toEqual([{ values: { DB_PASSWORD: value, DB_USER: 'budget' }, expected_version: 4 }])
  })

  it('reveals one value at a time, and keeps line breaks', async () => {
    open()
    const drawer = await updateBudget()
    click(drawer, 'Show the value of DB_PASSWORD')
    expect(drawer.getByLabelText<HTMLTextAreaElement>('Value of DB_PASSWORD').value).toBe(value)
    expect(drawer.getByLabelText('Value of DB_PASSWORD').tagName).toBe('TEXTAREA')
    expect(drawer.getByLabelText<HTMLInputElement>('Value of DATABASE_URL').type).toBe('password')
    click(drawer, 'Hide the value of DB_PASSWORD')
    expect(drawer.getByLabelText<HTMLInputElement>('Value of DB_PASSWORD').type).toBe('password')

    fireEvent.paste(drawer.getByLabelText('Value of DB_PASSWORD'), { clipboardData: { getData: () => 'first\r\nsecond\r\n' } })
    const masked = drawer.getByLabelText<HTMLInputElement>('Value of DB_PASSWORD')
    expect(masked.readOnly).toBe(true)
    expect(masked.value).not.toContain('first')
    click(drawer, 'Show the value of DB_PASSWORD')
    expect(drawer.getByLabelText<HTMLTextAreaElement>('Value of DB_PASSWORD').value).toBe('first\nsecond\n')
  })

  it('explains invalid names before it sends anything', async () => {
    open()
    fireEvent.click(await screen.findByRole('button', { name: 'Add secret' }))
    const drawer = await dialog('Add secret')
    const save = (target: string, topic: string, key: string) => {
      type(drawer.getByLabelText('App'), target)
      type(drawer.getByLabelText('Topic'), topic)
      type(drawer.getByLabelText('Name of key 1'), key)
      type(drawer.getByLabelText(/^Value of/), 'x')
      click(drawer, 'Save secret')
    }
    save('../sys', 'db', 'KEY')
    expect(drawer.getByText(/^Name and topic consist of/)).toBeTruthy()
    save('budget', 'smtp', 'DB-PASSWORD')
    expect(drawer.getByText(/^A key consists of/)).toBeTruthy()
    await waitFor(() => {
      save('budget', 'db', 'KEY')
      expect(drawer.getByText(/exists already/)).toBeTruthy()
    })
    click(drawer, 'Add key')
    type(drawer.getByLabelText('Topic'), 'smtp')
    type(drawer.getByLabelText('Name of key 2'), 'KEY')
    click(drawer, 'Save secret')
    expect(drawer.getByText('Each key can appear only once.')).toBeTruthy()
    expect(server.changes()).toEqual([])
  })

  it('keeps what was entered if the user cancels the step-up or the server refuses', async () => {
    open()
    const drawer = await updateBudget()
    click(drawer, 'Save secret')
    click(await dialog('Confirm it’s you'), 'Cancel')
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Confirm it’s you' })).toBeNull())
    await waitFor(() => expect(drawer.getByRole<HTMLButtonElement>('button', { name: 'Save secret' }).disabled).toBe(false))
    expect(drawer.getByLabelText<HTMLInputElement>('Value of DB_PASSWORD').value).toBe(value)
    expect(server.changes()).toHaveLength(1)

    server.steppedUp = true
    server.refusal = 'The secret has changed in the meantime.'
    click(drawer, 'Save secret')
    expect(await drawer.findByText('The secret has changed in the meantime.')).toBeTruthy()
    expect(drawer.getByLabelText<HTMLInputElement>('Value of DB_PASSWORD').value).toBe(value)
  })
})

describe('A change in progress', () => {
  /** Lets the server answer changes only when the result is called. */
  function delayChanges() {
    let release = () => {}
    const released = new Promise<void>((resolve) => (release = resolve))
    const answer = fetch
    vi.stubGlobal('fetch', async (path: string, init?: RequestInit) => {
      if (init?.method) await released
      return answer(path, init)
    })
    return () => release()
  }

  it.each([
    ['Update', 'Update secret', 'Save secret', 'Saved secret/apps/budget/db as version 5.'],
    ['Delete', 'Delete this secret?', 'Delete secret', 'Deleted secret/apps/budget/db.'],
  ])('keeps the dialog open until the server answers: %s', async (action, title, submit, result) => {
    server.steppedUp = true
    open()
    const release = delayChanges()
    if (action === 'Update') await updateBudget()
    else fireEvent.click(await screen.findByRole('button', { name: 'Delete secret/apps/budget/db' }))
    const question = await dialog(title)
    click(question, submit)
    expect(question.getByRole<HTMLButtonElement>('button', { name: 'Cancel' }).disabled).toBe(true)

    const element = screen.getByRole<HTMLDialogElement>('dialog', { name: title })
    fireEvent(element, new Event('cancel', { cancelable: true }))
    expect(screen.getByRole('dialog', { name: title })).toBe(element)
    // Browsers close the element at the second Escape, whatever the page does.
    element.close()
    fireEvent(element, new Event('close'))
    expect(element.open).toBe(true)

    act(release)
    expect(await screen.findByText(result)).toBeTruthy()
    expect(screen.queryByRole('dialog')).toBeNull()
  })
})

describe('Deletion', () => {
  it('asks for confirmation first, and for a step-up after that', async () => {
    open()
    fireEvent.click(await screen.findByRole('button', { name: 'Delete secret/apps/budget/db' }))
    const question = await dialog('Delete this secret?')
    expect(question.getByText('budget')).toBeTruthy()
    expect(server.changes()).toEqual([])
    click(question, 'Delete secret')
    click(await dialog('Confirm it’s you'), 'Simulate passkey')
    expect(await screen.findByText('Deleted secret/apps/budget/db.')).toBeTruthy()
    await waitFor(() => expect(paths()).toEqual(['secret/apps/docs/oidc', 'secret/platform/traefik/cloudflare']))
    const path = '/api/v1/admin/secrets/apps/budget/db'
    expect(server.changes()).toEqual([`DELETE ${path}`, 'POST /api/v1/demo/step-up', `DELETE ${path}`])
  })

  it('does nothing if the user cancels', async () => {
    open()
    fireEvent.click(await screen.findByRole('button', { name: 'Delete secret/apps/budget/db' }))
    click(await dialog('Delete this secret?'), 'Cancel')
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(server.changes()).toEqual([])
  })
})

describe('Step-up with an identity provider', () => {
  /** Pretends to be the window of the provider. */
  function stubPopup() {
    const popup = { opener: window as Window | null, close: vi.fn(), location: { replace: vi.fn<(address: string) => void>() } }
    const openWindow = vi.fn<typeof window.open>(() => popup as unknown as Window)
    vi.stubGlobal('open', openWindow)
    return { popup, openWindow }
  }
  const report = (confirmed: boolean) => {
    const channel = new BroadcastChannel(STEP_UP_CHANNEL)
    channel.postMessage({ confirmed })
    channel.close()
  }
  const put = 'PUT /api/v1/admin/secrets/apps/budget/db'
  const start = 'POST /api/v1/auth/step-up?return_to=%2Fstep-up'

  it('opens another window and saves once the identity is confirmed', async () => {
    const { popup, openWindow } = stubPopup()
    open('oidc')
    click(await updateBudget(), 'Save secret')
    const modal = await dialog('Confirm it’s you')
    click(modal, 'Confirm with passkey')
    // The window is opened while the browser handles the click, and before the server answers.
    expect(openWindow).toHaveBeenCalledWith('about:blank', '_blank', expect.stringContaining('popup'))
    expect(popup.opener).toBeNull()
    expect(popup.location.replace).not.toHaveBeenCalled()
    expect(await modal.findByText(/Waiting for you/)).toBeTruthy()
    await waitFor(() => expect(popup.location.replace).toHaveBeenCalledWith(`${provider}&return_to=/step-up`))
    // A step-up starts with a request that no link on another site can cause.
    expect(server.changes()).toEqual([put, start])
    expect(server.requests.filter((request) => request.includes('/auth/step-up'))).toEqual([start])

    act(() => report(false))
    expect(await modal.findByText(/was not confirmed/)).toBeTruthy()
    expect(server.changes()).toEqual([put, start])

    click(modal, 'Confirm with passkey')
    await modal.findByText(/Waiting for you/)
    await waitFor(() => expect(popup.location.replace).toHaveBeenCalledTimes(2))
    server.steppedUp = true
    act(() => report(true))
    expect(await screen.findByText('Saved secret/apps/budget/db as version 5.')).toBeTruthy()
    expect(server.changes()).toEqual([put, start, start, put])
    expect(popup.close).toHaveBeenCalled()
  })

  it('asks again if the server still does not know of the step-up', async () => {
    stubPopup()
    open('oidc')
    click(await updateBudget(), 'Save secret')
    const modal = await dialog('Confirm it’s you')
    click(modal, 'Confirm with passkey')
    await modal.findByText(/Waiting for you/)
    act(() => report(true))
    await waitFor(() => expect(server.changes()).toEqual([put, start, put]))
    expect(await screen.findByRole('button', { name: 'Confirm with passkey' })).toBeTruthy()
  })

  it('looks at the session when the user returns without a message', async () => {
    stubPopup()
    open('oidc')
    click(await updateBudget(), 'Save secret')
    const modal = await dialog('Confirm it’s you')
    click(modal, 'Confirm with passkey')
    await modal.findByText(/Waiting for you/)
    server.steppedUp = true
    fireEvent.focus(window)
    expect(await screen.findByText('Saved secret/apps/budget/db as version 5.')).toBeTruthy()
  })

  it('closes the window of the provider if the user cancels', async () => {
    const { popup } = stubPopup()
    open('oidc')
    click(await updateBudget(), 'Save secret')
    const modal = await dialog('Confirm it’s you')
    click(modal, 'Confirm with passkey')
    await modal.findByText(/Waiting for you/)
    await waitFor(() => expect(popup.location.replace).toHaveBeenCalled())
    click(modal, 'Cancel')
    expect(popup.close).toHaveBeenCalled()
    expect(server.changes()).toEqual([put, start])
  })

  it('opens nothing if the user cancels before the server has answered', async () => {
    const { popup } = stubPopup()
    const send = globalThis.fetch as (path: string, init?: RequestInit) => Promise<Response>
    let answer: (() => void) | undefined
    vi.stubGlobal(
      'fetch',
      vi.fn((path: string, init?: RequestInit) => {
        if (!path.startsWith('/api/v1/auth/step-up')) return send(path, init)
        return new Promise<Response>((resolve) => (answer = () => resolve(Response.json({ redirect_url: provider }))))
      }),
    )
    open('oidc')
    click(await updateBudget(), 'Save secret')
    const modal = await dialog('Confirm it’s you')
    click(modal, 'Confirm with passkey')
    await modal.findByText(/Waiting for you/)
    await waitFor(() => expect(answer).toBeDefined())
    click(modal, 'Cancel')
    expect(popup.close).toHaveBeenCalled()
    await act(async () => {
      answer?.()
      await new Promise((resolve) => setTimeout(resolve))
    })
    expect(popup.location.replace).not.toHaveBeenCalled()
  })

  it('closes the window and tells why if the identity provider cannot be reached', async () => {
    const { popup } = stubPopup()
    server.provider = false
    open('oidc')
    click(await updateBudget(), 'Save secret')
    const modal = await dialog('Confirm it’s you')
    click(modal, 'Confirm with passkey')
    expect(await modal.findByText('The identity provider cannot be reached.')).toBeTruthy()
    expect(popup.close).toHaveBeenCalled()
    expect(popup.location.replace).not.toHaveBeenCalled()
    expect(modal.getByRole('button', { name: 'Confirm with passkey' })).toBeTruthy()
    expect(server.changes()).toEqual([put, start])
  })

  it('does not open what is not a page', async () => {
    const { popup } = stubPopup()
    const answer = server.answer.bind(server)
    vi.spyOn(server, 'answer').mockImplementation((method, path, body) =>
      path.startsWith('/api/v1/auth/step-up') ? Response.json({ redirect_url: 'javascript:alert(1)' }) : answer(method, path, body),
    )
    open('oidc')
    click(await updateBudget(), 'Save secret')
    const modal = await dialog('Confirm it’s you')
    click(modal, 'Confirm with passkey')
    expect(await modal.findByText('The response could not be read.')).toBeTruthy()
    expect(popup.location.replace).not.toHaveBeenCalled()
    expect(popup.close).toHaveBeenCalled()
  })

  it('offers to continue in the same window if the browser blocks the other one', async () => {
    vi.stubGlobal('open', vi.fn(() => null))
    const navigate = vi.spyOn(thisWindow, 'open').mockImplementation(() => undefined)
    open('oidc')
    click(await updateBudget(), 'Save secret')
    const modal = await dialog('Confirm it’s you')
    click(modal, 'Confirm with passkey')
    // Not a link: following one would be a GET request, which starts nothing.
    expect(modal.queryByRole('link', { name: 'continue in this window' })).toBeNull()
    click(modal, 'continue in this window')
    await waitFor(() => expect(navigate).toHaveBeenCalledWith(`${provider}&return_to=/admin/security?tab=secrets`))
    expect(server.changes()).toEqual([put, 'POST /api/v1/auth/step-up?return_to=%2Fadmin%2Fsecurity%3Ftab%3Dsecrets'])
  })

  it('reports a step-up that failed in the same window, once', async () => {
    window.history.replaceState(null, '', '/admin/security?tab=secrets&step_up=failed')
    open('oidc')
    expect(await screen.findByText(/was not confirmed/)).toBeTruthy()
    expect(window.location.search).toBe('?tab=secrets')
    // It is no longer true once the user tries again.
    await updateBudget()
    expect(screen.queryByText(/was not confirmed/)).toBeNull()
  })
})

it('shows changes to secrets in the audit log', async () => {
  const event = (sequence: number, action: string, target: string, detail: string) => ({
    sequence,
    occurred_at: at,
    actor: 'alex@example.com (admin)',
    action,
    target,
    outcome: 'success',
    detail,
    prev_hash: 'a'.repeat(64),
    hash: 'b'.repeat(64),
  })
  const events = [
    event(3, 'secret.delete', 'secret/apps/docs/oidc', 'deleted all versions'),
    event(2, 'secret.write', 'secret/apps/budget/db', 'version 5, keys DATABASE_URL, DB_PASSWORD'),
    event(1, 'session.step_up', 'nodekeep', 'confirmed with a passkey'),
  ]
  const chain = { verified: true, checked_at: at, event_count: 3 }
  vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(Response.json({ events, verified: true, chain }))))
  render(<AuditCard limit={100} query="" hashes />)
  const rows = (await screen.findAllByRole('listitem')).map((row) => row.textContent)
  expect(rows).toHaveLength(3)
  expect(rows[0]).toContain('secret.delete secret/apps/docs/oidc')
  expect(rows[1]).toContain('version 5, keys DATABASE_URL, DB_PASSWORD')
  expect(rows[2]).toContain('session.step_up nodekeep')
  expect(screen.getByText('Hashes verified')).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
})

describe('Verification of the audit log', () => {
  const event = { sequence: 9, occurred_at: at, actor: 'alex@example.com (admin)', action: 'session.login', target: 'nodekeep', outcome: 'success', detail: '', prev_hash: 'a'.repeat(64), hash: 'b'.repeat(64) }
  const show = (body: object) => {
    vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(Response.json({ events: [event], ...body }))))
    render(<AuditCard limit={100} query="" />)
  }

  it('reports damage that is not among the events on the page', async () => {
    show({ verified: true, chain: { verified: false, checked_at: at, event_count: 4, problem: 'Audit event 5 was altered.' } })
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('failed after 4 intact events. Audit event 5 was altered. Do not rely on the log')
    expect(screen.getByText('Log fails verification')).toBeTruthy()
    expect(screen.queryByText('Hashes verified')).toBeNull()
    // The events stay visible: administrators need them to investigate.
    expect(screen.getAllByRole('listitem')).toHaveLength(1)
  })

  it('reports damage among the events on the page', async () => {
    show({ verified: false, chain: { verified: true, checked_at: at, event_count: 9 } })
    expect(await screen.findByText('Hash mismatch')).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('shows the events before the whole log was checked', async () => {
    show({ verified: true })
    expect(await screen.findByText('Hashes verified')).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()
  })
})
