import { readFile } from 'node:fs/promises'
import { expect, test } from '@playwright/test'
import { ended, ok, signIn } from './node'

test('sends messages', async ({ page }) => {
  await signIn(page, '/settings')
  await page.getByRole('link', { name: 'Turn on messages' }).click()
  await expect(page.getByRole('textbox', { name: 'Address', exact: true })).toHaveValue(/^https:\/\/ntfy\.sh\/nodekeep-\w{20,}$/)
  await page.getByRole('checkbox', { name: 'Storage' }).uncheck()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Change the messages')

  await page.goto('/settings')
  const messages = page.getByRole('region', { name: 'Messages' })
  await expect(messages).toContainText('https://ntfy.sh/nodekeep-')
  await expect(messages).toContainText('Failed jobs')
  await expect(messages).not.toContainText('Storage')
  await messages.getByRole('button', { name: 'Test messages' }).click()
  await expect(page.getByRole('heading', { name: 'Send the message A test' })).toBeVisible()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible()

  await page.goto('/settings/messages')
  await page.getByRole('button', { name: 'Turn off messages' }).click()
  await ended(page, 'Turn off messages')
})

test('shows the settings of now, also if another tab has changed them', async ({ page, context }) => {
  await signIn(page, '/settings/messages')
  const storage = page.getByRole('checkbox', { name: 'Storage' })
  await expect(storage).toBeChecked()

  const other = await context.newPage()
  await other.goto('/settings/messages')
  await other.getByRole('checkbox', { name: 'Storage' }).uncheck()
  await other.getByRole('button', { name: 'Save' }).click()
  await ended(other, 'Change the messages')

  await expect(storage).not.toBeChecked()

  await other.goto('/settings/messages')
  await other.getByRole('button', { name: 'Turn off messages' }).click()
  await ended(other, 'Turn off messages')
})

test('gives a sign of life to a service', async ({ page }) => {
  await signIn(page, '/settings/messages')
  const address = page.getByRole('textbox', { name: 'Address of the service' })
  await page.getByRole('checkbox', { name: 'Push messages' }).uncheck()
  await address.fill('https://signs.example.com/another')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('signs.example.com does not know this address.').first()).toBeVisible()

  await page.goto('/settings/messages')
  await page.getByRole('checkbox', { name: 'Push messages' }).uncheck()
  await address.fill('https://signs.example.com/home')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Change the sign of life')
  await page.goto('/settings')
  await expect(page.getByRole('region', { name: 'Messages' })).toContainText('https://signs.example.com/home')

  // Without an address, it is off.
  await page.goto('/settings/messages')
  await expect(page.getByRole('checkbox', { name: 'Push messages' })).not.toBeChecked()
  await address.fill('')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Turn off the sign of life')
  await page.goto('/settings')
  await expect(page.getByRole('link', { name: 'Turn on messages' })).toBeVisible()
})

test('asks for a mail server, and says what is missing', async ({ page }) => {
  await signIn(page, '/settings/messages')
  await page.getByRole('checkbox', { name: 'Push messages' }).uncheck()
  await expect(page.getByRole('button', { name: 'Save' })).toBeDisabled()
  await page.getByRole('checkbox', { name: 'Emails' }).check()
  await page.getByRole('textbox', { name: 'To' }).fill('alex@example.com')
  await page.getByRole('textbox', { name: 'From' }).fill('node@example.com')
  await page.getByRole('textbox', { name: 'Mail server' }).fill('smtp.example.com')
  await page.getByRole('textbox', { name: 'User' }).fill('alex')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Enter the password for the mail server.')).toBeVisible()
})

test('asks for a token of GitHub only if somebody wants to connect it', async ({ page }) => {
  await signIn(page, '/settings')
  const github = page.getByRole('region', { name: 'GitHub' })
  await expect(github).toContainText('Not connected')
  await expect(github.getByLabel(/^Token/)).toHaveCount(0)
  await github.getByRole('button', { name: 'Connect GitHub' }).click()
  await expect(github.getByLabel(/^Token/)).toHaveCount(2)
  await github.getByRole('button', { name: 'Cancel' }).click()
  await expect(github).toContainText('Not connected')
})

test('connects private repositories, and then private images', async ({ page }) => {
  await signIn(page, '/settings')
  const github = page.getByRole('region', { name: 'GitHub' })
  for (const [kind, name] of [['repositories', 'TOKEN'], ['images', 'PACKAGES_TOKEN']] as const) {
    await github.getByRole('button', { name: 'Connect GitHub' }).click()
    await github.getByLabel(`Token for private ${kind}`).fill('fake-github-token')
    await github.getByRole('button', { name: 'Connect GitHub' }).click()
    await ended(page, `Save ${name} of GitHub`)
    await ok(page)
    await expect(github.getByRole('link', { name: `Change the token for private ${kind}` })).toBeVisible()
  }
  await expect(github.getByRole('button')).toHaveCount(0)
  for (const name of ['TOKEN', 'PACKAGES_TOKEN']) {
    await page.goto('/secrets')
    await page.getByRole('button', { name: `Remove ${name} of GitHub`, exact: true }).click()
    await ended(page, `Remove ${name} of GitHub`)
  }
})

test('offers the token for private images also if GitHub refuses the other one', async ({ page }) => {
  await page.route('**/ListRepositories', (route) => route.fulfill({ json: { connected: true, refused: true, problem: 'GitHub does not accept the access of Nodekeep.' } }))
  await signIn(page, '/settings')
  const github = page.getByRole('region', { name: 'GitHub' })
  await expect(github).toContainText('GitHub does not accept the access of Nodekeep.')
  await expect(github.getByRole('link', { name: 'Change the token for private repositories' })).toHaveCount(1)
  await github.getByRole('button', { name: 'Connect GitHub' }).click()
  await expect(github.getByLabel('Token for private images')).toBeVisible()

  // Nobody has a token for images yet, so none can miss this one.
  await page.goto('/add-app')
  await page.getByRole('radio', { name: /^An image/ }).check()
  await page.getByRole('textbox', { name: 'Image' }).fill('ghcr.io/example/hidden:1')
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByText('If it is private, Nodekeep needs a token for it.')).toBeVisible()
  await expect(page.getByLabel('Token for private images')).toBeVisible()
})

test('downloads all settings without a secret', async ({ page }) => {
  await signIn(page, '/settings')
  const [download] = await Promise.all([page.waitForEvent('download'), page.getByRole('button', { name: 'Download all settings' }).click()])
  expect(download.suggestedFilename()).toBe('nodekeep.yaml')
  const content = await readFile(await download.path(), 'utf8')
  expect(content).toContain('ghcr.io/example/photos')
  expect(content).toContain('alex@example.com')
  expect(content).not.toContain('fake-password')
})

test('offers a new version of Nodekeep', async ({ page }) => {
  await signIn(page, '/settings')
  await page.getByRole('button', { name: 'Check for a new version' }).click()
  await expect(page.getByText('Version 1.1.0 is there.')).toBeVisible()
  // Every page offers it.
  await page.goto('/apps')
  await expect(page.getByText('Nodekeep 1.1.0 is there')).toBeVisible()
  await expect(page.getByRole('link', { name: 'What is new' })).toHaveAttribute('href', /\/releases\/tag\/v1\.1\.0$/)
  await page.getByRole('button', { name: 'Update Nodekeep' }).click()
  await expect(page.getByRole('heading', { name: 'Update Nodekeep to 1.1.0', level: 1 })).toBeVisible()
})
