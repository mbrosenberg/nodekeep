import { vi } from 'vitest'
import type { CurrentUser, Run } from '../api/client'

/** Shared by the tests of pages that start jobs. */
export const at = '2026-01-02T03:04:05Z'

export const user: CurrentUser = {
  id: 'admin',
  displayName: 'Alex',
  roles: ['admin'],
  authentication: { method: 'demo', passkey: true, authenticatedAt: at, stepUp: { active: false } },
}

export function run(id: string, kind: string, values: Partial<Run> = {}): Run {
  return { id, kind, title: `Run ${id}`, target: 'host', status: 'succeeded', actor: 'alex@example.com', initiator: 'alex@example.com', commit_sha: '', started_at: at, finished_at: at, summary: '', ...values }
}

/** Answers what every such page requests. A test adds the requests of its page. */
export class TestServer {
  steppedUp = false
  requests: string[] = []

  answer(request: string): Response {
    const [, id] = /^GET \/api\/v1\/admin\/runs\/(\w+)/.exec(request) ?? []
    if (request.includes('/logs')) return Response.json({ run_id: id, lines: [{ sequence: 1, timestamp: at, level: 'info', message: `Log of ${id}` }] })
    if (id) return Response.json(run(id, ''))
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
        return Promise.resolve(this.answer(request))
      }),
    )
  }
}
