import { expect, type Page, test } from '@playwright/test'
import { confirm, signIn } from './node'

async function check(page: Page) {
  await signIn(page, '/security/hardening')
  await page.getByRole('button', { name: 'Check the hardening' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 20_000 })
  await page.goto('/security/hardening')
}

test('fixes one rule, and takes it back', async ({ page }) => {
  await check(page)
  await page.getByRole('button', { name: 'Fix No programs for old protocols' }).click()
  await expect(page.getByRole('region', { name: 'What changes' })).toContainText('telnet')
  await confirm(page, 'Fix: No programs for old protocols')
  const run = page.url()
  await page.goto('/security/hardening')
  await expect(page.getByRole('button', { name: 'Fix No programs for old protocols' })).toHaveCount(0)
  await page.goto(run)
  await page.getByRole('button', { name: 'Undo' }).click()
  await confirm(page, 'Undo: Fix: No programs for old protocols')
  await page.goto('/security/hardening')
  await expect(page.getByRole('button', { name: 'Fix No programs for old protocols' })).toBeVisible()
})

test('waits until the user agrees that signing in still works', async ({ page }) => {
  await check(page)
  await page.getByRole('button', { name: 'Fix No SSH for root' }).click()
  await expect(page.getByLabel('Lines that differ')).toContainText('+PermitRootLogin no')
  await page.getByRole('link', { name: 'Confirm with passkey' }).click()
  await page.getByRole('link', { name: 'Alex Example' }).click()
  await page.getByRole('button', { name: 'Keep' }).click({ timeout: 20_000 })
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 20_000 })
})

test('accepts a rule with a reason', async ({ page }) => {
  await check(page)
  await page.getByRole('button', { name: 'Accept No file sharing without an app' }).click()
  await page.getByRole('textbox', { name: 'Reason' }).fill('The television needs it.')
  await page.getByRole('button', { name: 'Continue' }).click()
  await confirm(page, 'Accept: No file sharing without an app')
  await page.goto('/security/hardening')
  await page.getByRole('button', { name: /^Accepted/ }).click()
  await expect(page.getByText('The television needs it.')).toBeVisible()
  await page.getByRole('button', { name: 'End the acceptance of No file sharing without an app' }).click()
  await confirm(page, 'Stop accepting: No file sharing without an app')
})

test('fixes everything at once', async ({ page }) => {
  await check(page)
  await page.getByRole('button', { name: 'Fix all' }).click()
  await page.getByRole('link', { name: 'Confirm with passkey' }).click()
  await page.getByRole('link', { name: 'Alex Example' }).click()
  await page.getByRole('button', { name: 'Keep' }).click({ timeout: 20_000 })
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 20_000 })
  await page.goto('/security/hardening')
  await expect(page.getByRole('button', { name: 'Fix all' })).toHaveCount(0)
})
