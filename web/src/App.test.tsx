import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { App } from './App'

const adminModule = vi.hoisted(() => ({ loaded: vi.fn() }))
vi.mock('./admin/AdminShell', () => {
  adminModule.loaded()
  return { default: ({ path }: { path: string }) => <p>Admin area at {path}</p> }
})

class FakeEventSource extends EventTarget {
  static readonly CLOSED = 2
  readyState = 1
  onerror: (() => void) | null = null
  close = vi.fn()
}

/** Serves role through a fake API. Null means that there is no session. */
function serve(role: 'admin' | 'member' | null) {
  const requests: string[] = []
  vi.stubGlobal('EventSource', FakeEventSource)
  vi.stubGlobal('scrollTo', vi.fn())
  vi.stubGlobal(
    'fetch',
    vi.fn((path: string, init?: RequestInit) => {
      requests.push(`${init?.method ?? 'GET'} ${path}`)
      if (path === '/api/v1/auth/logout') return Promise.resolve(new Response(null, { status: 204 }))
      if (role === null) return Promise.resolve(Response.json({ title: 'Unauthorized', status: 401 }, { status: 401 }))
      const bodies: Record<string, unknown> = {
        '/api/v1/me': { id: '1', displayName: 'Alex', roles: [role], authentication: { method: 'oidc', passkey: false, authenticatedAt: '', stepUp: { active: false } } },
        '/api/v1/launcher': { groups: [], instance: { baseDomain: 'home.example.dev', version: '1' } },
      }
      const body = bodies[path]
      return Promise.resolve(body ? Response.json(body) : Response.json({ detail: 'No data.' }, { status: 503 }))
    }),
  )
  return requests
}

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  adminModule.loaded.mockClear()
})

describe('App', () => {
  // Runs first, because a module is loaded only once per file.
  it('neither loads the admin module nor requests admin data for members', async () => {
    window.history.replaceState(null, '', '/admin/host')
    const requests = serve('member')
    render(<App />)
    expect(await screen.findByRole('heading', { name: 'Administrators only' })).toBeTruthy()
    fireEvent.click(screen.getByRole('link', { name: 'Back to the launcher' }))
    expect(await screen.findByRole('heading', { name: 'Welcome back, Alex' })).toBeTruthy()
    expect(adminModule.loaded).not.toHaveBeenCalled()
    expect(requests.filter((request) => request.includes('/admin/'))).toEqual([])
  })

  it('opens the admin area for administrators', async () => {
    window.history.replaceState(null, '', '/admin/host/')
    serve('admin')
    render(<App />)
    expect(await screen.findByText('Admin area at /admin/host')).toBeTruthy()
  })

  it('asks for sign-in without a session and returns to the same page', async () => {
    window.history.replaceState(null, '', '/admin/apps')
    serve(null)
    render(<App />)
    expect((await screen.findByRole('link', { name: 'Sign in' })).getAttribute('href')).toBe('/auth/login?returnTo=%2Fadmin%2Fapps')
  })

  it('returns to the part of the page that the address names', async () => {
    window.history.replaceState(null, '', '/admin/apps?stack=docs')
    serve(null)
    render(<App />)
    expect((await screen.findByRole('link', { name: 'Sign in' })).getAttribute('href')).toBe('/auth/login?returnTo=%2Fadmin%2Fapps%3Fstack%3Ddocs')
  })

  it('reports a failed sign-in', async () => {
    window.history.replaceState(null, '', '/?login=failed')
    serve(null)
    render(<App />)
    expect((await screen.findByRole('alert')).textContent).toContain('did not succeed')
  })

  it('reports the result of a step-up to the page that waits for it, without a session', async () => {
    const channel = new BroadcastChannel('nodekeep:step-up')
    const messages: unknown[] = []
    channel.onmessage = (event: MessageEvent) => messages.push(event.data)
    const close = vi.spyOn(window, 'close').mockImplementation(() => undefined)
    const requests = serve(null)

    window.history.replaceState(null, '', '/step-up')
    const { unmount } = render(<App />)
    expect(screen.getByRole('heading', { name: 'Identity confirmed' })).toBeTruthy()
    unmount()
    window.history.replaceState(null, '', '/step-up?step_up=failed')
    render(<App />)
    expect(screen.getByRole('heading', { name: 'Your identity was not confirmed' })).toBeTruthy()

    await waitFor(() => expect(messages).toEqual([{ confirmed: true }, { confirmed: false }]))
    expect(close).toHaveBeenCalledTimes(2)
    expect(requests).toEqual([])
    channel.close()
  })

  it('signs out', async () => {
    const requests = serve('member')
    render(<App />)
    fireEvent.click(await screen.findByRole('button', { name: 'Sign out' }))
    expect(await screen.findByRole('heading', { name: 'You are signed out' })).toBeTruthy()
    expect(requests).toContain('POST /api/v1/auth/logout')
  })

  it('shows the sign-in page when the session ends', async () => {
    serve('member')
    render(<App />)
    await screen.findByRole('heading', { name: 'Welcome back, Alex' })
    act(() => void window.dispatchEvent(new Event('nodekeep:session-ended')))
    await waitFor(() => expect(screen.getByRole('link', { name: 'Sign in' })).toBeTruthy())
  })
})
