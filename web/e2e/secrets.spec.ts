import { expect, test } from '@playwright/test'
import { ended, ok, signIn } from './node'

test('adds a secret, shows it once, and removes it', async ({ page }) => {
  await signIn(page, '/secrets/add')
  const owners = page.getByRole('combobox', { name: 'Belongs to' })
  // The settings ask for the tokens of GitHub.
  await expect(owners.getByRole('option', { name: 'Traefik' })).toHaveCount(1)
  await expect(owners.getByRole('option', { name: 'GitHub' })).toHaveCount(0)
  await owners.selectOption('Recipes')
  await page.getByRole('textbox', { name: 'Name' }).fill('MAPS_KEY')
  await page.getByLabel('Value', { exact: true }).fill('fake-maps-key')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('fake-maps-key')).toHaveCount(0)
  await ended(page, 'Save MAPS_KEY of Recipes')

  await page.goto('/secrets')
  await page.getByRole('link', { name: 'MAPS_KEY' }).click()
  await page.getByRole('button', { name: 'Show value' }).click()
  await ended(page, 'Show MAPS_KEY of Recipes')
  await expect(page.getByText('fake-maps-key')).toBeVisible()
  await expect(page.getByRole('list', { name: 'Log' })).not.toContainText('fake-maps-key')

  await page.goto('/history?show=secrets')
  await expect(page.getByRole('row').filter({ hasText: 'MAPS_KEY' }).first()).toContainText('Alex Example')
  await page.goto('/secrets')
  await page.getByRole('button', { name: 'Remove MAPS_KEY of Recipes' }).click()
  await ended(page, 'Remove MAPS_KEY of Recipes')
})

test('gives an app an access of its own', async ({ page }) => {
  await signIn(page, '/apps/photos/configuration')
  await page.getByRole('region', { name: 'Access to OpenBao' }).getByRole('checkbox', { name: /^web asks/ }).check()
  await page.getByRole('button', { name: 'Save the access of Photos' }).click()
  await ended(page, 'Let Photos read OpenBao')
  await page.getByRole('button', { name: 'Undo' }).click()
  await ended(page, 'Undo: Let Photos read OpenBao')
})

test('shows the recovery key', async ({ page }) => {
  await signIn(page, '/backups')
  await page.getByRole('button', { name: 'Show value of the recovery key' }).click()
  await ended(page, 'Show the recovery key')
  await expect(page.getByText('fake-recovery-key')).toBeVisible()
})

test('renews the access of Nodekeep to OpenBao', async ({ page }) => {
  await signIn(page, '/containers/openbao')
  await page.getByRole('button', { name: 'Renew the access of Nodekeep' }).click()
  await ended(page, 'Renew the access of Nodekeep to OpenBao')
  await page.goto('/secrets')
  await expect(page.getByRole('link', { name: 'DB_PASSWORD' }).first()).toBeVisible()
})

test('leads back to the file that a new secret is for', async ({ page }) => {
  await signIn(page, '/apps/recipes/configuration')
  await page.getByRole('link', { name: 'Edit compose.yaml' }).click()
  const file = page.getByRole('textbox', { name: 'compose.yaml' })
  await file.fill((await file.inputValue()).replace(/^( +)image: .*$/m, '$&\n$1labels:\n$1  note: ${NOTE_KEY}'))
  await page.getByRole('link', { name: 'Add it' }).click()
  await page.getByRole('button', { name: 'Cancel' }).click()
  await expect(file).toBeVisible()
})

test('leaves nothing on the screen that is gone', async ({ page }) => {
  await signIn(page, '/secrets/add?path=apps%2Frecipes&name=OLD_KEY')
  await page.getByLabel('Value', { exact: true }).fill('fake-old-key')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Save OLD_KEY of Recipes')
  await ok(page)
  await page.getByRole('link', { name: 'OLD_KEY' }).click()
  await page.getByRole('button', { name: 'Remove OLD_KEY' }).click()
  await ended(page, 'Remove OLD_KEY of Recipes')
  await page.goBack()
  await expect(page.getByText('There is no such secret.')).toBeVisible()
  await page.goForward()
  await ok(page)
  await expect(page.getByRole('heading', { name: 'Secrets', level: 1 })).toBeVisible()
  await expect(page.getByRole('link', { name: 'OLD_KEY' })).toHaveCount(0)
})
