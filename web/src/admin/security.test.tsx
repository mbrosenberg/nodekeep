import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { CurrentUser, Secret, SecretsStatus } from '../api/client'
import { AccountContext } from '../lib/account'
import { STEP_UP_CHANNEL } from '../lib/stepUp'
import { AuditCard } from './history'
import { SecurityPage } from './SecurityPage'

const at = '2026-01-02T03:04:05Z'
const value = 'correct-horse-battery-staple'

function secret(scope: Secret['scope'], target: string, topic: string, keys: string[], values: Partial<Secret> = {}): Secret {
  return { path: `secret/${scope}/${target}/${topic}`, scope, target, topic, keys, version: 4, updated_at: at, referenced_by: [target], ...values }
}

/** A server that asks for a step-up before each change, like the real one. */
class Server {
  secrets = [
    secret('apps', 'budget', 'db', ['DATABASE_URL', 'DB_PASSWORD']),
    secret('apps', 'docs', 'oidc', ['OIDC_CLIENT_ID', 'OIDC_CLIENT_SECRET'], { referenced_by: [] }),
    secret('platform', 'traefik', 'cloudflare', ['CF_DNS_API_TOKEN'], { referenced_by: null }),
  ]
  status: Partial<SecretsStatus> = {}
  steppedUp = false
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
        return Response.json({ title: 'Forbidden', status: 403, detail, code: 'step_up_required', step_up_url: '/api/v1/auth/step-up', window_seconds: 300 }, { status: 403 })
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
  window.history.replaceState(null, '', '/admin/security')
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

  it('marks what does not exist yet', async () => {
    open()
    expect(await screen.findByRole('heading', { name: 'Vulnerability scanning' })).toBeTruthy()
    expect(screen.getAllByText('Planned · M4')).toHaveLength(2)
    expect(screen.queryByText('Planned · M3')).toBeNull()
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
    const popup = { opener: window, close: vi.fn() }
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

  it('opens another window and saves once the identity is confirmed', async () => {
    const { popup, openWindow } = stubPopup()
    open('oidc')
    click(await updateBudget(), 'Save secret')
    const modal = await dialog('Confirm it’s you')
    click(modal, 'Confirm with passkey')
    expect(openWindow).toHaveBeenCalledWith('/api/v1/auth/step-up?return_to=%2Fstep-up', '_blank', expect.stringContaining('popup'))
    expect(popup.opener).toBeNull()
    expect(await modal.findByText(/Waiting for you/)).toBeTruthy()
    expect(server.changes()).toEqual([put])

    act(() => report(false))
    expect(await modal.findByText(/was not confirmed/)).toBeTruthy()
    expect(server.changes()).toEqual([put])

    click(modal, 'Confirm with passkey')
    await modal.findByText(/Waiting for you/)
    server.steppedUp = true
    act(() => report(true))
    expect(await screen.findByText('Saved secret/apps/budget/db as version 5.')).toBeTruthy()
    expect(server.changes()).toEqual([put, put])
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
    await waitFor(() => expect(server.changes()).toEqual([put, put]))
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
    click(modal, 'Cancel')
    expect(popup.close).toHaveBeenCalled()
    expect(server.changes()).toEqual([put])
  })

  it('offers a redirect if the browser blocks the window', async () => {
    vi.stubGlobal('open', vi.fn(() => null))
    open('oidc')
    click(await updateBudget(), 'Save secret')
    const modal = await dialog('Confirm it’s you')
    click(modal, 'Confirm with passkey')
    const link = await modal.findByRole('link', { name: 'continue in this window' })
    expect(link.getAttribute('href')).toBe('/api/v1/auth/step-up?return_to=%2Fadmin%2Fsecurity')
  })

  it('reports a step-up that failed in the same window, once', async () => {
    window.history.replaceState(null, '', '/admin/security?step_up=failed')
    open('oidc')
    expect(await screen.findByText(/was not confirmed/)).toBeTruthy()
    expect(window.location.search).toBe('')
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
  vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(Response.json({ events, verified: true }))))
  render(<AuditCard limit={100} query="" hashes />)
  const rows = (await screen.findAllByRole('listitem')).map((row) => row.textContent)
  expect(rows).toHaveLength(3)
  expect(rows[0]).toContain('secret.delete secret/apps/docs/oidc')
  expect(rows[1]).toContain('version 5, keys DATABASE_URL, DB_PASSWORD')
  expect(rows[2]).toContain('session.step_up nodekeep')
})
