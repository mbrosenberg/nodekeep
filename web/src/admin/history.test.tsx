import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { AuditCard } from './history'
import { at } from './testServer'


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

it('shows a long log bit by bit', async () => {
  const events = Array.from({ length: 15 }, (_, index) => ({
    sequence: 15 - index,
    occurred_at: at,
    actor: 'alex@example.com (admin)',
    action: 'session.login',
    target: 'nodekeep',
    outcome: 'success',
    detail: '',
    prev_hash: 'a'.repeat(64),
    hash: 'b'.repeat(64),
  }))
  vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(Response.json({ events, verified: true }))))
  render(<AuditCard limit={100} query="" />)
  expect(await screen.findAllByRole('listitem')).toHaveLength(12)
  fireEvent.click(screen.getByRole('button', { name: 'Show all 15' }))
  expect(screen.getAllByRole('listitem')).toHaveLength(15)
  expect(screen.queryByRole('button', { name: /^Show all/ })).toBeNull()
})
