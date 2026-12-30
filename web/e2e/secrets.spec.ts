import { expect, test } from '@playwright/test'
import { confirm, signIn } from './node'

test('adds a secret, shows it once, and removes it', async ({ page }) => {
  await signIn(page, '/secrets/add')
  await page.getByRole('combobox', { name: 'Belongs to' }).selectOption('Recipes')
  await page.getByRole('textbox', { name: 'Name' }).fill('MAPS_KEY')
  await page.getByLabel('Value', { exact: true }).fill('fake-maps-key')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('fake-maps-key')).toHaveCount(0)
  await confirm(page, 'Save MAPS_KEY of Recipes')

  await page.goto('/secrets')
  await page.getByRole('link', { name: 'MAPS_KEY' }).click()
  await page.getByRole('button', { name: 'Show value' }).click()
  await confirm(page, 'Show MAPS_KEY of Recipes')
  await expect(page.getByText('fake-maps-key')).toBeVisible()
  await expect(page.getByRole('list', { name: 'Log' })).not.toContainText('fake-maps-key')

  await page.goto('/secrets/reads')
  await expect(page.getByRole('row').filter({ hasText: 'MAPS_KEY' }).first()).toContainText('Alex Example')
  await page.goto('/secrets')
  await page.getByRole('button', { name: 'Remove MAPS_KEY of Recipes' }).click()
  await confirm(page, 'Remove MAPS_KEY of Recipes')
})

test('gives an app an access of its own', async ({ page }) => {
  await signIn(page, '/secrets/access')
  await page.getByRole('region', { name: 'Photos' }).getByRole('checkbox', { name: /^web asks/ }).check()
  await page.getByRole('button', { name: 'Save the access of Photos' }).click()
  await expect(page.getByRole('link', { name: 'Confirm with passkey' })).toBeVisible()
})

test('shows the recovery key', async ({ page }) => {
  await signIn(page, '/secrets/vault')
  await page.getByRole('button', { name: 'Show value of the recovery key' }).click()
  await confirm(page, 'Show the recovery key')
  await expect(page.getByText('fake-recovery-key')).toBeVisible()
})

test('renews the access of Nodekeep to OpenBao', async ({ page }) => {
  await signIn(page, '/secrets/vault')
  await page.getByRole('button', { name: 'Renew the access of Nodekeep' }).click()
  await confirm(page, 'Renew the access of Nodekeep to OpenBao')
  await page.goto('/secrets')
  await expect(page.getByRole('link', { name: 'DB_PASSWORD' }).first()).toBeVisible()
})
