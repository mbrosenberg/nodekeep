import { expect, test } from '@playwright/test'
import { choose, ended, logOf, ok, panelOf, signIn } from './node'

test('stops an app, and takes it back', async ({ page }) => {
  await signIn(page, '/apps')
  const photos = page.getByRole('row', { name: /^Photos/ })
  await expect(photos).toContainText('Runs')
  await choose(page, 'Photos', 'Stop Photos')
  await ended(page, 'Stop Photos')
  await expect(await logOf(page)).toContainText('Photos is not reachable until you start it again.')

  await page.goto('/apps')
  await expect(photos).toContainText('Stopped by you')
  await page.goto('/history')
  await page.getByRole('button', { name: 'Undo Stop Photos' }).click()
  await ended(page, 'Undo: Stop Photos')
  await page.goto('/apps')
  await expect(photos).toContainText('Runs')
  await page.goto('/history')
  await expect(page.getByRole('row').filter({ hasText: /Stop Photos/ }).filter({ hasText: 'undone' }).first()).toBeVisible()
})

test('asks nothing before it shuts the node down', async ({ page }) => {
  await signIn(page, '/nodes')
  // Without an answer, the stand-in of the node goes on.
  const planned = page.waitForRequest('**/PlanChange')
  await page.route('**/ApplyPlan', (route) => route.fulfill({ status: 409, json: { code: 'aborted', message: 'This node stays on.' } }))
  await page.getByRole('button', { name: 'Shut down the node' }).click()
  expect((await planned).postDataJSON()).toMatchObject({ change: { shutDownNode: {} } })
  await expect(page.getByRole('alert').filter({ hasText: 'This node stays on.' })).toBeVisible()
  await expect(page.getByRole('dialog')).toHaveCount(0)
})

test('restarts a service of the platform', async ({ page }) => {
  await signIn(page, '/nodes/platform')
  await expect(page.getByRole('row', { name: /^Pocket ID/ }).getByRole('menuitem', { name: /^Stop/, includeHidden: true })).toHaveCount(0)
  await choose(page, 'CoreDNS', 'Restart CoreDNS')
  await ended(page, 'Restart CoreDNS')
  await expect(await logOf(page)).toContainText('Test coredns')
  const problems = page.getByRole('button', { name: 'Only problems' })
  await problems.click()
  await expect(page.getByRole('list', { name: 'Log' })).toContainText('Nothing.')
  await expect(page.getByRole('button', { name: 'Download' })).toBeDisabled()
  await problems.click()
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Download' }).click()
  expect((await download).suggestedFilename()).toBe('Restart CoreDNS.log')
})

test('finds something in the history', async ({ page }) => {
  await signIn(page, '/history')
  await expect(page.getByText('Signed in').first()).toBeVisible()
  await page.getByRole('searchbox', { name: 'Find in the history' }).fill('there is no such thing')
  await expect(page.getByText('Nothing matches.')).toBeVisible()
})

test('shows a run over the history for an address that leads to it', async ({ page }) => {
  await signIn(page, '/nodes/platform')
  await choose(page, 'CoreDNS', 'Restart CoreDNS')
  await ended(page, 'Restart CoreDNS')
  const run = new URL(page.url()).searchParams.get('run') ?? ''
  await page.goto(`/runs/${run}`)
  await expect(page).toHaveURL(`/history?run=${run}`)
  await expect(panelOf(page).getByRole('heading', { name: 'Restart CoreDNS' })).toBeVisible()
  // An update of Nodekeep loads the page again.
  await page.reload()
  await ended(page, 'Restart CoreDNS')
  await ok(page)
  await expect(page).toHaveURL('/history')
  await expect(page.getByRole('heading', { name: 'History', level: 1 })).toBeVisible()
})

test('shows the steps of a run in the history, without another page', async ({ page }) => {
  // What somebody types is looked for a moment later, and the new list would close the row again.
  await signIn(page, '/history?text=CoreDNS')
  const details = page.getByRole('button', { name: 'Details: Restart CoreDNS', exact: true }).first()
  const history = page.getByRole('table', { name: 'History' })
  await details.click()
  await expect(page).toHaveURL(/open=/)
  await expect(history.getByRole('list', { name: 'Steps' })).toBeVisible()
  await history.getByRole('button', { name: 'Show log' }).click()
  await expect(history.getByRole('list', { name: 'Log' })).toContainText('Test coredns')
  await details.click()
  await expect(history.getByRole('list', { name: 'Steps' })).toHaveCount(0)
  await expect(page.getByRole('searchbox', { name: 'Find in the history' })).toHaveValue('CoreDNS')
})

test('leads nobody away from the page that they have opened meanwhile', async ({ page }) => {
  await signIn(page, '/apps')
  const menu = page.getByRole('navigation').first()
  await menu.getByRole('link', { name: 'Nodes' }).click()
  await page.getByRole('navigation', { name: 'Nodes' }).getByRole('link', { name: 'Platform' }).click()
  let start = () => {}
  const wait = new Promise<void>((resolve) => (start = resolve))
  await page.route('**/PlanChange', async (route) => {
    await wait
    await route.continue()
  })
  await choose(page, 'CoreDNS', 'Restart CoreDNS')
  await menu.getByRole('link', { name: 'Secrets' }).click()
  await expect(page.getByRole('heading', { name: 'Secrets', level: 1 })).toBeVisible()
  start()
  // There, its word alone would say nothing.
  await expect(page.getByRole('main').getByText('Restart CoreDNS: done.')).toBeVisible()
  await expect(page.getByRole('heading', { name: 'Secrets', level: 1 })).toBeVisible()
  await expect(page).toHaveURL('/secrets')
})

test('skips to the content without a step in the history', async ({ page }) => {
  await signIn(page, '/apps')
  await page.getByRole('navigation').first().getByRole('link', { name: 'Secrets' }).click()
  await expect(page.getByRole('heading', { name: 'Secrets', level: 1 })).toBeVisible()
  await page.getByRole('link', { name: 'Skip to the content' }).focus()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('main')).toBeFocused()
  await page.goBack()
  await expect(page.getByRole('heading', { name: 'Apps', level: 1 })).toBeVisible()
})

test('signs out', async ({ page }) => {
  await signIn(page, '/apps')
  await page.getByRole('button', { name: 'Sign out' }).click()
  await expect(page.getByRole('link', { name: 'Sign in with passkey' })).toBeVisible()
  await page.goto('/nodes/platform')
  await expect(page.getByRole('link', { name: 'Sign in with passkey' })).toBeVisible()
})
