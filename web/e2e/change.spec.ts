import { expect, test } from '@playwright/test'
import { confirm, signIn } from './node'

test('stops an app, and takes it back', async ({ page }) => {
  await signIn(page, '/apps')
  const photos = page.getByRole('row', { name: /^Photos/ })
  await expect(photos).toContainText('healthy')
  await photos.getByRole('button', { name: 'Stop Photos' }).click()
  await expect(page.getByText('Photos is not reachable until you start it again.')).toBeVisible()
  await confirm(page, 'Stop Photos')

  await page.goto('/apps')
  await expect(photos).toContainText('stopped')
  await page.goto('/history')
  await page.getByRole('button', { name: 'Undo Stop Photos' }).click()
  await confirm(page, 'Undo: Stop Photos')
  await page.goto('/apps')
  await expect(photos).toContainText('healthy')
  await page.goto('/history')
  await expect(page.getByRole('listitem').filter({ hasText: /^.*Stop Photos/ }).filter({ hasText: 'undone' }).first()).toBeVisible()
})

test('changes nothing without a confirmation', async ({ page }) => {
  await signIn(page, '/apps')
  await page.getByRole('button', { name: 'Restart Recipes' }).click()
  await expect(page.getByRole('heading', { name: 'Restart Recipes' })).toBeVisible()
  await page.getByRole('button', { name: 'Cancel' }).click()
  await expect(page.getByRole('heading', { name: 'Apps' })).toBeVisible()
  await page.goto('/history')
  await expect(page.getByText('Restart Recipes')).toHaveCount(0)
})

test('the passkey of someone else confirms nothing', async ({ page }) => {
  await signIn(page, '/apps')
  await page.getByRole('button', { name: 'Restart Recipes' }).click()
  await page.getByRole('link', { name: 'Confirm with passkey' }).click()
  await page.getByRole('link', { name: 'Sam Example' }).click()
  await expect(page.getByText('Nodekeep did not accept the confirmation.')).toBeVisible()
  await expect(page.getByRole('heading', { name: 'Restart Recipes' })).toBeVisible()
})

test('restarts a service of the platform', async ({ page }) => {
  await signIn(page, '/platform')
  await expect(page.getByRole('row', { name: /^Pocket ID/ }).getByRole('button', { name: /^Stop/ })).toHaveCount(0)
  await page.getByRole('button', { name: 'Restart CoreDNS' }).click()
  await confirm(page, 'Restart CoreDNS')
  await expect(page.getByRole('list', { name: 'Log' })).toContainText('Test coredns')
  await page.getByRole('button', { name: 'Only problems' }).click()
  await expect(page.getByRole('list', { name: 'Log' })).toContainText('Nothing.')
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

test('signs out', async ({ page }) => {
  await signIn(page, '/apps')
  await page.getByRole('button', { name: 'Sign out' }).click()
  await expect(page.getByRole('link', { name: 'Sign in with passkey' })).toBeVisible()
  await page.goto('/platform')
  await expect(page.getByRole('link', { name: 'Sign in with passkey' })).toBeVisible()
})
