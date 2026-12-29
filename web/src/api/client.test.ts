import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError, applyFirewall, applyImageUpdate, applySelfUpgrade, get, imageUpdatePath, startScanOf, StepUpRequiredError, type ImageChange, type Run } from './client'

const at = '2026-01-02T03:04:05Z'
const commit = 'c4e8a17f0b9d52634e7a8c1f3d6b50927ae4f18d'
const accepted: Run = { id: '7', kind: 'image.update', title: 'Update web of photos to 2.5.0', target: 'photos', status: 'running', actor: 'alex@example.com', initiator: 'alex@example.com', commit_sha: commit, started_at: at, finished_at: null, summary: '' }
const review: ImageChange = { stack: 'photos', service: 'web', path: 'stacks/photos/compose.yaml', line: 3, current_image: 'demo/photos:2.4.1', proposed_image: 'demo/photos:2.5.0', commit_sha: commit, has_remote: true }

/** Answers every request with the same response, and records what was sent. */
function server(response: () => Response) {
  const requests: string[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn((path: string, init?: RequestInit) => {
      requests.push([init?.method ?? 'GET', path, ...(typeof init?.body === 'string' ? [init.body] : [])].join(' '))
      return Promise.resolve(response())
    }),
  )
  return requests
}

afterEach(() => vi.unstubAllGlobals())

describe('requests of the command center', () => {
  it('sends what each operation needs, and nothing else', async () => {
    const requests = server(() => Response.json(accepted, { status: 202 }))
    await startScanOf({ container: 'photos-web' })
    await applyImageUpdate(review, '2.5.0')
    await applyFirewall(commit)
    await applySelfUpgrade('v0.4.1')
    expect(requests).toEqual([
      'POST /api/v1/admin/posture/scan {"container":"photos-web"}',
      `POST /api/v1/admin/stacks/photos/image-update {"service":"web","tag":"2.5.0","commit_sha":"${commit}"}`,
      `POST /api/v1/admin/firewall/apply {"commit_sha":"${commit}"}`,
      'POST /api/v1/admin/self-upgrade/apply {"version":"v0.4.1"}',
    ])
  })

  it('reviews an image update with an encoded service and tag', async () => {
    const requests = server(() => Response.json(review))
    const path = imageUpdatePath('photos', 'web', '2.5.0&service=db')
    expect(path).toBe('/api/v1/admin/stacks/photos/image-update?service=web&tag=2.5.0%26service%3Ddb')
    expect((await get(path)).proposed_image).toBe('demo/photos:2.5.0')
    expect(requests).toEqual([`GET ${path}`])
  })

  it('asks for a step-up, and passes other refusals on', async () => {
    const detail = 'Confirm your identity with your passkey to continue.'
    server(() => Response.json({ status: 403, detail, code: 'step_up_required', step_up_url: '/api/v1/auth/step-up', step_up_method: 'POST', window_seconds: 300 }, { status: 403 }))
    await expect(applySelfUpgrade('v0.4.1')).rejects.toBeInstanceOf(StepUpRequiredError)

    server(() => Response.json({ status: 409, detail: 'Rule 1 of firewall.yaml blocks incoming connections to port 22.' }, { status: 409 }))
    const refusal = await applyFirewall(commit).catch((cause: unknown) => cause)
    expect(refusal).toBeInstanceOf(ApiError)
    expect((refusal as ApiError).message).toContain('port 22')
  })
})
