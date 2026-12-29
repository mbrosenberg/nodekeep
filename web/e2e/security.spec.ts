import { expect, type Page, test } from '@playwright/test'
import { confirm, signIn } from './node'

async function scan(page: Page) {
  await signIn(page, '/security')
  await page.getByRole('button', { name: 'Scan everything' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 20_000 })
}

test('patches one package of the node, and goes back', async ({ page }) => {
  await scan(page)
  await page.goto('/security')
  await page.getByRole('button', { name: 'Apply patch openssl' }).click()
  await expect(page.getByRole('region', { name: 'What it closes' })).toContainText('CVE-2099-0201')
  await confirm(page, 'Patch openssl')
  await page.goto('/security/cves')
  await expect(page.getByRole('link', { name: 'CVE-2099-0301' })).toBeVisible()
  await expect(page.getByRole('link', { name: 'CVE-2099-0201' })).toHaveCount(0)
  await page.goBack()
  await page.getByRole('button', { name: 'Undo' }).click()
  await confirm(page, 'Undo: Patch openssl')
  await page.goto('/security/cves')
  await expect(page.getByRole('link', { name: 'CVE-2099-0201' })).toBeVisible()
})

test('leads from a vulnerability to its patch', async ({ page }) => {
  await scan(page)
  await page.goto('/apps')
  await page.getByRole('link', { name: 'Vulnerabilities of photos-web' }).click()
  await page.getByRole('link', { name: 'CVE-2099-0101' }).click()
  await expect(page.getByText('Known already')).toBeVisible()
  await expect(page.getByText('It runs without root')).toBeVisible()
  await page.getByRole('button', { name: 'Apply patch Photos' }).click()
  await confirm(page, 'Patch Photos')
  await page.goto('/security/cves/CVE-2099-0101')
  await expect(page.getByText('This node does not have this vulnerability any more.')).toBeVisible()
})

test('applies the patches that somebody has chosen', async ({ page }) => {
  await scan(page)
  await page.goto('/security')
  await expect(page.getByRole('button', { name: 'Apply all patches' })).toBeVisible()
  await page.getByRole('checkbox', { name: 'Choose sudo' }).check()
  await page.getByRole('checkbox', { name: 'Choose Traefik' }).check()
  await page.getByRole('button', { name: 'Apply selected' }).click()
  await confirm(page, 'Apply 2 patches')
  await page.goto('/security')
  await expect(page.getByRole('checkbox', { name: 'Choose glibc' })).toBeVisible()
  await expect(page.getByRole('checkbox', { name: 'Choose sudo' })).toHaveCount(0)
})

test('accepts a vulnerability without a patch for a while', async ({ page }) => {
  await scan(page)
  await page.goto('/security/cves')
  await page.getByRole('button', { name: /^No patch yet/ }).click()
  await page.getByRole('link', { name: 'Accept CVE-2099-0801' }).click()
  await page.getByRole('textbox', { name: 'Reason' }).fill('Nobody sorts files of others here.')
  await page.getByRole('button', { name: 'Accept' }).click()
  await confirm(page, 'Accept CVE-2099-0801')
  await page.goto('/security/accepted')
  await expect(page.getByRole('row', { name: /CVE-2099-0801/ })).toContainText('Nobody sorts files of others here.')
  await page.getByRole('button', { name: 'End the acceptance of CVE-2099-0801' }).click()
  await confirm(page, 'Stop accepting CVE-2099-0801')
})
