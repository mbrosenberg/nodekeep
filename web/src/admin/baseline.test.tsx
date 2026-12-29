import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Baseline, BaselineControl, Run } from '../api/client'
import { AccountContext } from '../lib/account'
import { initialLive, LiveContext } from '../lib/live'
import { HostPage } from './HostPage'
import { at, run, TestServer, user } from './testServer'

const checked = 'POST /api/v1/admin/baseline/check'
const applied = 'POST /api/v1/admin/baseline/apply'

function control(id: string, name: string, status: BaselineControl['status'], summary = ''): BaselineControl {
  return { id, name, category: 'Containers', status, summary }
}

class Server extends TestServer {
  baseline: Baseline = {
    playbook: 'site.yml',
    status: 'drifted',
    runner: { status: 'ready', message: '' },
    last_checked_at: at,
    last_applied_at: null,
    controls: [
      control('ssh-root-login', 'SSH root login disabled', 'pass', 'Matches the playbook.'),
      control('docker-log-rotation', 'Docker daemon log rotation', 'drifted', 'Differs from the playbook: Configure the Docker daemon.'),
    ],
  }

  override answer(request: string): Response {
    switch (request) {
      case 'GET /api/v1/admin/baseline':
        return Response.json(this.baseline)
      case checked:
        return Response.json(run('c1', 'baseline.check'), { status: 202 })
      case applied:
        return this.startProtected(run('a1', 'baseline.apply'))
    }
    return super.answer(request)
  }
}

let server: Server

beforeEach(() => {
  server = new Server()
  server.install('/admin/host')
})

function page(runs: Run[] = [], query = '') {
  return (
    <AccountContext value={{ user, switchRole: vi.fn(), signOut: vi.fn() }}>
      <LiveContext value={{ ...initialLive, runs: Object.fromEntries(runs.map((item) => [item.id, item])) }}>
        <HostPage query={query} />
      </LiveContext>
    </AccountContext>
  )
}

const card = () => within(screen.getByRole('region', { name: 'Host baseline' }))
const button = (name: string) => screen.getByRole<HTMLButtonElement>('button', { name })
const row = (name: string) => within(screen.getByText(name).closest('tr') as HTMLElement)

describe('Host baseline', () => {
  it('shows the state of each control', async () => {
    render(page())
    expect(await card().findByText('1 drifted')).toBeTruthy()
    expect(card().getByText('site.yml')).toBeTruthy()
    expect(card().getByText('1 of 2 pass')).toBeTruthy()
    expect(card().getByText('Never')).toBeTruthy()
    expect(row('SSH root login disabled').getByText('Pass')).toBeTruthy()
    expect(row('Docker daemon log rotation').getByText('Drifted')).toBeTruthy()
    expect(row('Docker daemon log rotation').getByText(/Configure the Docker daemon/)).toBeTruthy()
  })

  it('checks the host without a step-up', async () => {
    render(page())
    await card().findByText('1 drifted')
    fireEvent.click(button('Check baseline'))
    expect(await screen.findByText('Log of c1')).toBeTruthy()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(server.changes()).toEqual([checked])
  })

  it('applies the playbook after a step-up', async () => {
    render(page())
    await screen.findByText('Step-up required for changes')
    fireEvent.click(button('Apply baseline'))
    const modal = within(await screen.findByRole('dialog', { name: 'Confirm it’s you' }))
    expect(server.changes()).toEqual([applied])
    fireEvent.click(modal.getByRole('button', { name: 'Simulate passkey' }))
    expect(await screen.findByText('Log of a1')).toBeTruthy()
    expect(server.changes()).toEqual([applied, 'POST /api/v1/demo/step-up', applied])
    expect(await screen.findByText(/^Step-up active/)).toBeTruthy()
  })

  it('does nothing if the user cancels the step-up', async () => {
    render(page())
    await screen.findByText('Step-up required for changes')
    fireEvent.click(button('Apply baseline'))
    const modal = within(await screen.findByRole('dialog', { name: 'Confirm it’s you' }))
    act(() => modal.getByRole('button', { name: 'Cancel' }).click())
    await waitFor(() => expect(button('Apply baseline').disabled).toBe(false))
    expect(card().queryByRole('alert')).toBeNull()
    expect(server.changes()).toEqual([applied])
  })

  it('loads the controls again when a run of somebody else ends', async () => {
    const other = run('x1', 'baseline.apply', { status: 'running', finished_at: null })
    const { rerender } = render(page([other]))
    expect(await screen.findByText('Log of x1')).toBeTruthy()
    await card().findByText('1 drifted')
    expect(button('Applying…').disabled).toBe(true)
    expect(button('Check baseline').disabled).toBe(true)

    server.baseline = { ...server.baseline, status: 'pass', last_applied_at: at, controls: server.baseline.controls.map((item) => ({ ...item, status: 'pass' })) }
    rerender(page([run('x1', 'baseline.apply')]))
    expect(await card().findByText('Compliant')).toBeTruthy()
    expect(card().getByText('2 of 2 pass')).toBeTruthy()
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
    render(page())
    expect(await card().findByText(text)).toBeTruthy()
    expect(button('Check baseline').disabled).toBe(true)
    expect(button('Apply baseline').disabled).toBe(true)
    expect(card().queryByText('Compliant')).toBeNull()
  })

  it('reports a step-up that failed in the same window', async () => {
    window.history.replaceState(null, '', '/admin/host?step_up=failed')
    render(page())
    expect(await screen.findByText(/the baseline was not applied/)).toBeTruthy()
    expect(window.location.search).toBe('')
  })

  it('filters the controls', async () => {
    render(page([], 'docker'))
    expect(await screen.findByText('Docker daemon log rotation')).toBeTruthy()
    expect(screen.queryByText('SSH root login disabled')).toBeNull()
  })
})
