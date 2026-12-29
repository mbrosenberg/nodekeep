import { act } from '@testing-library/react'
import { vi } from 'vitest'
import type { Container, ContainerHardening, CurrentUser, HardeningFact, ImageUpdate, Run, ScannedImage, SecurityPosture, Severity, Vulnerability } from '../api/client'

/** Shared by the tests of pages that start jobs. */
export const at = '2026-01-02T03:04:05Z'

/** The commit of the configuration repository. */
export const sha = 'c4e8a17f0b9d52634e7a8c1f3d6b50927ae4f18d'

export const user: CurrentUser = {
  id: 'admin',
  displayName: 'Alex',
  roles: ['admin'],
  authentication: { method: 'demo', passkey: true, authenticatedAt: at, stepUp: { active: false } },
}

export function run(id: string, kind: string, values: Partial<Run> = {}): Run {
  return { id, kind, title: `Run ${id}`, target: 'host', status: 'succeeded', actor: 'alex@example.com', initiator: 'alex@example.com', commit_sha: '', started_at: at, finished_at: at, summary: '', ...values }
}

/** The event stream of the server. A test sends what the server would. */
export class FakeEventSource extends EventTarget {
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

export function container(name: string, stack: string, values: Partial<Container> = {}): Container {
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
    scope: 'app',
    role: 'app',
    ...values,
  }
}

/** A vulnerability of the image of Photos, unless the values say otherwise. */
export function finding(number: number, severity: Severity, values: Partial<Vulnerability> = {}): Vulnerability {
  const id = `CVE-2099-${String(number).padStart(4, '0')}`
  return {
    id,
    package: 'libimage',
    installed_version: '2.4.0',
    fixed_version: '2.4.1',
    severity,
    target: 'demo/photos:2.4.1',
    title: `Title of ${id}`,
    container_names: ['photos-web'],
    stack_name: 'photos',
    scope: 'app',
    waived: false,
    waiver: null,
    ...values,
  }
}

function countBySeverity(findings: Vulnerability[]) {
  const number = (severity: Severity) => findings.filter((item) => item.severity === severity).length
  return { critical: number('critical'), high: number('high'), medium: number('medium'), low: number('low'), unknown: number('unknown') }
}

/** A target of the scans, with the counts of its findings among all. */
export function scanned(image: string, findings: Vulnerability[], values: Partial<ScannedImage> = {}): ScannedImage {
  const own = findings.filter((item) => item.target === image)
  return { image, last_scanned_at: at, container_names: [], stack_name: '', scope: 'app', counts: countBySeverity(own), failed: false, ...values }
}

export function posture(vulnerabilities: Vulnerability[], images: ScannedImage[] = [], values: Partial<SecurityPosture> = {}): SecurityPosture {
  return {
    scanner: { status: 'ready', message: '' },
    last_scan: {
      finished_at: at,
      target_count: images.length,
      failed_target_count: 0,
      counts: countBySeverity(vulnerabilities),
      vulnerabilities,
      images,
      waived_count: vulnerabilities.filter((item) => item.waived).length,
    },
    certificate: {
      status: 'valid',
      subject: 'home.example.net',
      dns_names: ['home.example.net', '*.home.example.net'],
      issuer: 'Example CA R1',
      expires_at: at,
      days_remaining: 61,
      message: '',
    },
    waivers: [],
    waivers_message: '',
    observed_at: at,
    ...values,
  }
}

/** A newer tag for the image of a service. */
export function imageUpdate(stack: string, from: string, to: string | null, values: Partial<ImageUpdate> = {}): ImageUpdate {
  return {
    image: `demo/${stack}:${from}`,
    stack,
    service: 'web',
    container_names: [`${stack}-web`],
    scope: 'app',
    current_tag: from,
    available_tag: to,
    update_available: to !== null,
    status: to === null ? 'current' : 'available',
    message: '',
    checked_at: at,
    managed: true,
    ...values,
  }
}

const checks: HardeningFact['check'][] = ['non_root', 'not_privileged', 'read_only_rootfs', 'no_docker_sock', 'caps_dropped', 'no_new_privileges', 'memory_limit_set', 'isolated_from_control_net', 'no_public_ports']

/** How a container is confined. Every check passes but the named ones, of which the expected ones are no findings. */
export function hardening(of: Container, failed: Partial<Record<HardeningFact['check'], 'expected' | 'finding'>> = {}): ContainerHardening {
  const facts = checks.map((check) => ({ check, passed: !(check in failed), expected: failed[check] === 'expected', reason: check in failed ? `Reason for ${check}.` : '' }))
  return { container_id: of.id, container_name: of.name, stack: of.stack, scope: of.scope, role: of.role, facts, finding_count: facts.filter((fact) => !fact.passed && !fact.expected).length }
}

/** Answers what every such page requests. A test adds the requests of its page. */
export class TestServer {
  steppedUp = false
  requests: string[] = []
  /** What the page has sent with its requests, in their order. */
  bodies: unknown[] = []
  /** The runs that the server has started. Any other run that the page asks for has succeeded. */
  runs: Record<string, Run> = {}

  start(id: string, kind: string, title: string): Run {
    const started = run(id, kind, { title, status: 'running', finished_at: null })
    this.runs[id] = started
    return started
  }

  /** Ends a run, and tells the page. */
  finish(id: string, summary: string, status: Run['status'] = 'succeeded') {
    const ended = { ...this.runs[id], status, finished_at: at, summary } as Run
    this.runs[id] = ended
    FakeEventSource.latest.send('run.updated', ended)
  }

  answer(request: string): Response | Promise<Response> {
    const [, id] = /^GET \/api\/v1\/admin\/runs\/(\w+)/.exec(request) ?? []
    if (request.includes('/logs')) return Response.json({ run_id: id, lines: [{ sequence: 1, timestamp: at, level: 'info', message: `Log of ${id}` }] })
    if (id) return Response.json(this.runs[id] ?? run(id, ''))
    switch (request) {
      case 'GET /api/v1/me':
        return Response.json({ ...user, ...(this.steppedUp && { step_up_valid_until: new Date(Date.now() + 299_000).toISOString() }) })
      case 'POST /api/v1/demo/step-up':
        this.steppedUp = true
        return Response.json(user)
    }
    return Response.json({ detail: 'No data.' }, { status: 503 })
  }

  /** Accepts a run, but only after a step-up. */
  startProtected(accepted: Run): Response {
    if (this.steppedUp) return Response.json(accepted, { status: 202 })
    const detail = 'Confirm your identity with your passkey to continue.'
    return Response.json({ title: 'Forbidden', status: 403, detail, code: 'step_up_required', step_up_url: '/api/v1/auth/step-up', step_up_method: 'POST', window_seconds: 300 }, { status: 403 })
  }

  changes(): string[] {
    return this.requests.filter((request) => !request.startsWith('GET'))
  }

  /** Receives all requests of the page at path from now on. */
  install(path: string) {
    window.history.replaceState(null, '', path)
    vi.stubGlobal(
      'fetch',
      vi.fn((path: string, init?: RequestInit) => {
        const request = `${init?.method ?? 'GET'} ${path}`
        this.requests.push(request)
        if (typeof init?.body === 'string') this.bodies.push(JSON.parse(init.body))
        return Promise.resolve(this.answer(request))
      }),
    )
  }
}
