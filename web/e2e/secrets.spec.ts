import { expect, test } from '@playwright/test'
import { ended, logOf, ok, show, signIn, undo } from './node'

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
  const secret = page.getByRole('button', { name: 'MAPS_KEY of Recipes', exact: true })
  await secret.click()
  const secrets = page.getByRole('table', { name: 'Secrets' })
  await expect(secrets).toContainText('apps/recipes/MAPS_KEY')
  await expect(secrets).toContainText('by Alex Example')
  const row = secrets.getByRole('row').filter({ has: secret })
  await expect(row).toContainText('Not yet')
  await page.getByRole('button', { name: 'Show value of MAPS_KEY of Recipes' }).click()
  await expect(page.getByText('fake-maps-key')).toBeVisible()
  // The list knows at once who has looked at it.
  await expect(row).toContainText('by Alex Example')
  await page.getByRole('button', { name: 'Hide value of MAPS_KEY of Recipes' }).click()
  await expect(page.getByText('fake-maps-key')).toHaveCount(0)
  await show(page, 'Show MAPS_KEY of Recipes')
  await expect(await logOf(page)).not.toContainText('fake-maps-key')

  // Another value is a new version, and the one before can come back.
  await ok(page)
  await page.getByRole('button', { name: 'Show value of MAPS_KEY of Recipes' }).click()
  await expect(page.getByText('fake-maps-key')).toBeVisible()
  await page.getByRole('link', { name: 'Change MAPS_KEY of Recipes' }).click()
  await page.getByLabel('New value', { exact: true }).last().fill('fake-other-key')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Save MAPS_KEY of Recipes')
  await ok(page)
  await expect(secret).toHaveAttribute('aria-expanded', 'true')
  // What it was before is not its value any more.
  await expect(page.getByRole('button', { name: 'Show value of MAPS_KEY of Recipes' })).toBeVisible()
  await expect(page.getByText('fake-maps-key')).toHaveCount(0)
  await page.getByRole('button', { name: 'Restore version 1 of MAPS_KEY' }).click()
  await ended(page, /^(Restore|Go back to) /)
  await ok(page)

  await page.getByRole('link', { name: 'Show in History' }).click()
  await expect(page.getByRole('row').filter({ hasText: 'MAPS_KEY' }).first()).toContainText('Alex Example')
  await page.goto('/secrets')
  await secret.click()
  await page.getByRole('button', { name: 'Remove MAPS_KEY of Recipes' }).click()
  await ended(page, 'Remove MAPS_KEY of Recipes')
})

test('gives an app an access of its own', async ({ page }) => {
  await signIn(page, '/apps/photos/configuration')
  await page.getByRole('region', { name: 'Access to OpenBao' }).getByRole('checkbox', { name: /^web asks/ }).check()
  await page.getByRole('button', { name: 'Save the access of Photos' }).click()
  await ended(page, 'Let Photos read OpenBao')
  await undo(page)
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
  await expect(page.getByRole('button', { name: 'DB_PASSWORD of Photos', exact: true })).toBeVisible()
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
  await page.getByRole('button', { name: 'OLD_KEY of Recipes', exact: true }).click()
  const open = page.url()
  await page.getByRole('button', { name: 'Remove OLD_KEY of Recipes' }).click()
  await ended(page, 'Remove OLD_KEY of Recipes')
  await ok(page)
  await expect(page.getByRole('heading', { name: 'Secrets', level: 1 })).toBeVisible()
  await expect(page.getByRole('button', { name: 'OLD_KEY of Recipes', exact: true })).toHaveCount(0)
  // Whoever has just removed it knows that.
  await expect(page).not.toHaveURL(/open=/)
  await expect(page.getByText('There is no such secret')).toHaveCount(0)
  await page.goto(open)
  await expect(page.getByText('There is no such secret')).toBeVisible()
})
