import { expect, test } from '@playwright/test'
import { confirm, signIn } from './node'

test('sets up backups, makes one, and restores an app from it', async ({ page }) => {
  await signIn(page, '/backups')
  await page.getByRole('radio', { name: /^A disk/ }).check()
  await expect(page.getByRole('combobox', { name: 'Disk' })).toContainText('USB disk backup')
  await page.getByRole('button', { name: 'Save' }).click()
  await confirm(page, 'Set up backups')
  await expect(page.getByRole('region', { name: 'Recovery key' })).toContainText('fake-recovery-key')

  await page.goto('/backups')
  await expect(page.getByText('There is no backup yet')).toBeVisible()
  await page.getByRole('button', { name: 'Back up everything' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 40_000 })
  await page.goto('/backups')
  await expect(page.getByText('Everything has a backup')).toBeVisible()
  await expect(page.getByRole('row', { name: /^Photos/ })).toContainText('today')

  await page.getByRole('link', { name: 'Restore Photos' }).click()
  await page.getByRole('button', { name: 'Test this backup' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 20_000 })
  await page.goto('/backups/photos')
  await expect(page.getByRole('radio', { name: /Tested/ })).toBeChecked()

  await page.getByRole('button', { name: /^Restore Photos from today/ }).click()
  await confirm(page, /^Restore Photos from .* next to the running app$/)
  await page.goto('/apps')
  await expect(page.getByRole('row', { name: /^Photos/ })).toHaveCount(2)

  await page.goto('/apps/photos-restored/configuration')
  await page.getByRole('checkbox', { name: /^Delete its data/ }).check()
  await page.getByRole('button', { name: /^Remove Photos/ }).click()
  await confirm(page, /^Remove Photos/)
})

test('leaves a volume out of the backups of an app', async ({ page }) => {
  await signIn(page, '/backups/photos')
  await page.getByRole('checkbox', { name: /^photos_data/ }).uncheck()
  await page.getByRole('button', { name: 'Save what the backups contain' }).click()
  await confirm(page, 'Choose what the backups of Photos contain')
  await page.goto('/backups/photos')
  await expect(page.getByRole('checkbox', { name: /^photos_data/ })).not.toBeChecked()
})

test('shows what a server needs', async ({ page }) => {
  await signIn(page, '/backups/target')
  await page.getByRole('radio', { name: /^A server/ }).check()
  await expect(page.getByText(/^ssh-ed25519 /)).toBeVisible()
  await page.getByRole('textbox', { name: 'Server' }).fill('backup.example.net')
  await page.getByRole('textbox', { name: 'User' }).fill('backup')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('region', { name: 'What changes' })).toContainText('SHA256:')
})
