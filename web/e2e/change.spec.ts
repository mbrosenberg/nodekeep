import { expect, test } from '@playwright/test'
import { ended, ok, signIn } from './node'

test('stops an app, and takes it back', async ({ page }) => {
  await signIn(page, '/apps')
  const photos = page.getByRole('row', { name: /^Photos/ })
  await expect(photos).toContainText('healthy')
  await photos.getByRole('button', { name: 'Stop Photos' }).click()
  await ended(page, 'Stop Photos')
  await expect(page.getByRole('list', { name: 'Log' })).toContainText('Photos is not reachable until you start it again.')

  await page.goto('/apps')
  await expect(photos).toContainText('stopped')
  await page.goto('/history')
  await page.getByRole('button', { name: 'Undo Stop Photos' }).click()
  await ended(page, 'Undo: Stop Photos')
  await page.goto('/apps')
  await expect(photos).toContainText('healthy')
  await page.goto('/history')
  await expect(page.getByRole('listitem').filter({ hasText: /^.*Stop Photos/ }).filter({ hasText: 'undone' }).first()).toBeVisible()
})

test('asks only before what nothing can take back', async ({ page }) => {
  await signIn(page, '/nodes')
  await page.getByRole('button', { name: 'Shut down the node' }).click()
  const question = page.getByRole('dialog', { name: 'Shut down the node?' })
  await expect(question).toContainText('Nodekeep cannot turn the node on.')
  await question.getByRole('button', { name: 'Cancel' }).click()
  await expect(question).toBeHidden()
  await page.getByRole('button', { name: 'Shut down the node' }).click()
  await expect(question).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('button', { name: 'Shut down the node' })).toBeEnabled()
  await page.goto('/history')
  await expect(page.getByText('Signed in').first()).toBeVisible()
  await expect(page.getByText('Shut down the node')).toHaveCount(0)
})

test('restarts a service of the platform', async ({ page }) => {
  await signIn(page, '/nodes/platform')
  await expect(page.getByRole('row', { name: /^Pocket ID/ }).getByRole('button', { name: /^Stop/ })).toHaveCount(0)
  await page.getByRole('button', { name: 'Restart CoreDNS' }).click()
  await ended(page, 'Restart CoreDNS')
  await expect(page.getByRole('list', { name: 'Log' })).toContainText('Test coredns')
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

test('comes back from a run to where the user was', async ({ page }) => {
  await signIn(page, '/history')
  await page.getByRole('searchbox', { name: 'Find in the history' }).fill('CoreDNS')
  await page.getByRole('link', { name: 'Open Restart CoreDNS' }).first().click()
  await ended(page, 'Restart CoreDNS')
  // An update of Nodekeep loads the page again.
  await page.reload()
  await ok(page)
  await expect(page.getByRole('searchbox', { name: 'Find in the history' })).toHaveValue('CoreDNS')

  const run = await page.getByRole('link', { name: 'Open Restart CoreDNS' }).first().getAttribute('href')
  await page.goto('about:blank')
  await page.goto(run ?? '')
  await ok(page)
  await expect(page.getByRole('heading', { name: 'History' })).toBeVisible()
})

test('comes back to where the user has gone while a run was starting', async ({ page }) => {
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
  await page.getByRole('button', { name: 'Restart CoreDNS' }).click()
  await menu.getByRole('link', { name: 'Secrets' }).click()
  await page.getByRole('link', { name: 'Add secret' }).click()
  await page.getByRole('button', { name: 'Cancel' }).click()
  await expect(page.getByRole('heading', { name: 'Secrets', level: 1 })).toBeVisible()
  start()
  await ended(page, 'Restart CoreDNS')
  await ok(page)
  await expect(page.getByRole('heading', { name: 'Secrets', level: 1 })).toBeVisible()
})

test('keeps a run in the history when another one starts', async ({ page }) => {
  await signIn(page, '/nodes/platform')
  let start = () => {}
  const wait = new Promise<void>((resolve) => (start = resolve))
  await page.route('**/PlanChange', async (route) => {
    await wait
    await route.continue()
  })
  await page.getByRole('button', { name: 'Restart CoreDNS' }).click()
  await page.getByRole('button', { name: 'Restart Traefik' }).click()
  start()
  const title = page.getByRole('heading', { name: /^Restart (CoreDNS|Traefik)$/, level: 1 })
  await expect(title).toBeVisible()
  await expect.poll(() => page.evaluate(() => (history.state as { __TSR_index: number }).__TSR_index)).toBe(2)
  await page.goBack()
  await expect(title).toBeVisible()
  await expect(page).toHaveURL(/\/runs\//)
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
