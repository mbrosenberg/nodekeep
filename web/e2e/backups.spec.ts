import { readFile } from 'node:fs/promises'
import { expect, test } from '@playwright/test'
import { agree, ended, ok, signIn } from './node'

test('sets up backups, makes one, and restores an app from it', async ({ page }) => {
  await signIn(page, '/apps')
  await page.getByRole('navigation').first().getByRole('link', { name: 'Backups' }).click()
  await page.getByRole('radio', { name: /^A disk/ }).check()
  await expect(page.getByRole('combobox', { name: 'Disk' })).toContainText('USB disk backup')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Set up backups')
  await expect(page.getByRole('region', { name: 'Recovery key' })).toContainText('fake-recovery-key')

  await ok(page)
  await expect(page.getByText('There is no backup yet')).toBeVisible()
  await page.getByRole('button', { name: 'Back up everything' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 40_000 })
  await page.goto('/backups')
  await expect(page.getByText('Everything has a backup')).toBeVisible()
  await expect(page.getByRole('row', { name: /^Photos/ })).toContainText('today')

  await page.getByRole('link', { name: 'Restore Photos' }).click()
  await page.getByRole('button', { name: 'Test this backup' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 20_000 })
  await ok(page)
  await expect(page.getByRole('radio', { name: /Tested/ })).toBeChecked()

  await page.getByRole('button', { name: /^Restore Photos from today/ }).click()
  await ended(page, /^Restore Photos from .* next to the running app$/)
  await ok(page)
  await expect(page.getByRole('row', { name: /^Photos/ })).toHaveCount(2)

  await page.goto('/apps/photos-restored/configuration')
  await page.getByRole('checkbox', { name: /^Delete its data/ }).check()
  await page.getByRole('button', { name: /^Remove Photos/ }).click()
  await agree(page, /^Remove Photos/)
  await ended(page, /^Remove Photos/)
})

test('downloads a file of a backup, and brings back only that', async ({ page }) => {
  await signIn(page, '/backups/photos')
  await page.getByRole('link', { name: 'Show the files of this backup' }).click()
  await expect(page.getByRole('row', { name: /photos-db\.sql/ })).toContainText('Database as SQL')
  await page.getByRole('link', { name: 'photos_data' }).click()
  await page.getByRole('link', { name: 'albums' }).click()
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Download holiday.txt' }).click()
  const file = await download
  expect(file.suggestedFilename()).toBe('holiday.txt')
  expect(await readFile(await file.path(), 'utf8')).toContain('pictures')

  await page.getByRole('button', { name: 'Restore holiday.txt' }).click()
  await ended(page, /^Restore photos_data\/albums\/holiday.txt from/)
  await ok(page)
  await expect(page.getByRole('heading', { name: 'albums', level: 1 })).toBeVisible()
})

test('copies the backups to a second place, and swaps both', async ({ page }) => {
  await signIn(page, '/backups')
  const second = page.getByRole('region', { name: 'Second place' })
  await second.getByRole('link', { name: 'Add a second place' }).click()
  await page.getByRole('radio', { name: /^A disk/ }).check()
  await page.getByRole('textbox', { name: 'Folder' }).fill('/copies')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Set up a second place for backups')
  await ok(page)
  await expect(second).toContainText('/copies on USB disk backup')
  await expect(second).toContainText('today')

  await second.getByRole('button', { name: 'Swap places for backups' }).click()
  await ended(page, 'Use the backups at /copies on USB disk backup')
  await ok(page)
  await expect(second).toContainText('/nodekeep on USB disk backup')
  await expect(page.getByRole('row', { name: /^Photos/ })).toContainText('today')

  await second.getByRole('button', { name: 'Swap places for backups' }).click()
  await ended(page, 'Use the backups at /nodekeep on USB disk backup')
  await ok(page)
  await second.getByRole('link', { name: 'Change the second place' }).click()
  await page.getByRole('button', { name: 'Remove the second place' }).click()
  await ended(page, 'Remove the second place for backups')
  await ok(page)
  await expect(second).toContainText('only in one place')
})

test('leaves a volume out of the backups of an app', async ({ page }) => {
  await signIn(page, '/backups/photos')
  await page.getByRole('checkbox', { name: /^photos_data/ }).uncheck()
  await page.getByRole('button', { name: 'Save what the backups contain' }).click()
  await ended(page, 'Choose what the backups of Photos contain')
  await page.goto('/backups/photos')
  await expect(page.getByRole('checkbox', { name: /^photos_data/ })).not.toBeChecked()
})

test('needs no secret for a folder of the node', async ({ page }) => {
  await signIn(page, '/backups/target')
  await page.getByRole('radio', { name: /^A folder of this node/ }).check()
  await expect(page.getByRole('textbox', { name: 'Folder' })).toHaveValue('/var/backups/nodekeep')
  await expect(page.getByLabel(/^Recovery key/)).toHaveCount(0)
  await page.getByRole('checkbox', { name: /^Another Nodekeep/ }).check()
  await expect(page.getByLabel(/^Recovery key/)).toBeVisible()
})

test('shows what a server needs', async ({ page }) => {
  await signIn(page, '/backups/target')
  await page.getByRole('radio', { name: /^A server/ }).check()
  await expect(page.getByText(/^ssh-ed25519 /)).toBeVisible()
  await page.getByRole('textbox', { name: 'Server' }).fill('backup.example.net')
  await expect(page.getByRole('button', { name: 'Save' })).toBeVisible()
})
