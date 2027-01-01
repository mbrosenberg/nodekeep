import { readFile } from 'node:fs/promises'
import { expect, type Page, test } from '@playwright/test'
import { choose, ended, ok, signIn } from './node'

/** One of the lines of the page Settings. */
const line = (page: Page, name: string) => page.getByRole('list', { name: 'Settings', exact: true }).getByRole('listitem').filter({ has: page.getByRole('heading', { name }) })

test('sends messages', async ({ page }) => {
  await signIn(page, '/settings')
  await expect(line(page, 'Messages')).toContainText('Off.')
  await page.getByRole('link', { name: 'Turn on messages' }).click()
  await expect(page.getByRole('textbox', { name: 'Address', exact: true })).toHaveValue(/^https:\/\/ntfy\.sh\/nodekeep-\w{20,}$/)
  await page.getByRole('checkbox', { name: 'Storage' }).uncheck()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Change the messages')

  await page.goto('/settings')
  await expect(line(page, 'Messages')).toContainText('On. Push messages to your phone.')
  await page.getByRole('link', { name: 'Change messages' }).click()
  await expect(page.getByRole('checkbox', { name: 'Failed jobs' })).toBeChecked()
  await expect(page.getByRole('checkbox', { name: 'Storage' })).not.toBeChecked()
  await page.getByRole('button', { name: 'Test messages' }).click()
  await ended(page, /Send the message A test/)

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
  await signIn(page, '/settings')
  await page.getByRole('link', { name: 'Turn on the sign of life' }).click()
  const address = page.getByRole('textbox', { name: 'Address of the service' })
  await address.fill('https://signs.example.com/another')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('signs.example.com does not know this address.').first()).toBeVisible()

  await page.goto('/settings/sign-of-life')
  await address.fill('https://signs.example.com/home')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Change the sign of life')
  await page.goto('/settings')
  await expect(line(page, 'Sign of life')).toContainText('Calls an address every 5 minutes')

  // The messages have a page of their own, and leave the address as it is.
  await page.getByRole('link', { name: 'Turn on messages' }).click()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Change the messages')
  await page.goto('/settings/messages')
  await page.getByRole('button', { name: 'Turn off messages' }).click()
  await ended(page, 'Turn off messages')

  // Without an address, it is off.
  await page.goto('/settings/sign-of-life')
  await expect(address).toHaveValue('https://signs.example.com/home')
  await address.fill('')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Turn off the sign of life')
  await page.goto('/settings')
  await expect(page.getByRole('link', { name: 'Turn on the sign of life' })).toBeVisible()
})

test('connects private repositories, and then private images', async ({ page }) => {
  await signIn(page, '/settings')
  await expect(line(page, 'GitHub')).toContainText('Not connected')
  for (const [kind, name] of [['repositories', 'TOKEN'], ['images', 'PACKAGES_TOKEN']] as const) {
    await page.goto('/settings')
    await line(page, 'GitHub').getByRole('link', { name: /^(Connect GitHub|Change the connection with GitHub)$/ }).click()
    await expect(page.getByLabel(/^Token/)).toHaveCount(2)
    await page.getByLabel(`Token for private ${kind}`).fill('fake-github-token')
    await page.getByRole('button', { name: 'Save' }).click()
    await ended(page, `Save ${name} of GitHub`)
    await ok(page)
    await expect(line(page, 'GitHub')).toContainText('Connected as example.')
  }
  await expect(line(page, 'GitHub')).toContainText('Nodekeep reads your private repositories and images.')
  for (const name of ['TOKEN', 'PACKAGES_TOKEN']) {
    await page.goto(`/secrets?open=platform/github/${name}`)
    await page.getByRole('button', { name: `Remove ${name} of GitHub`, exact: true }).click()
    await ended(page, `Remove ${name} of GitHub`)
  }
})

test('says why GitHub cannot be read, and takes another token', async ({ page }) => {
  await page.route('**/ListRepositories', (route) => route.fulfill({ json: { connected: true, refused: true, problem: 'GitHub does not accept the access of Nodekeep.' } }))
  await signIn(page, '/settings')
  await expect(line(page, 'GitHub')).toContainText('GitHub does not accept the access of Nodekeep.')
  await line(page, 'GitHub').getByRole('link', { name: 'Change the connection with GitHub' }).click()
  await expect(page.getByLabel('Token for private repositories')).toBeVisible()
  await expect(page.getByLabel('Token for private images')).toBeVisible()

  // Nobody has a token for images yet, so none can miss this one.
  await page.goto('/add-app')
  await page.getByRole('radio', { name: /^An image/ }).check()
  await page.getByRole('textbox', { name: 'Image' }).fill('ghcr.io/example/hidden:1')
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByText('If it is private, Nodekeep needs a token for it.')).toBeVisible()
  await expect(page.getByLabel('Token for private images')).toBeVisible()
})

test('shows each setting, also if another one cannot be read', async ({ page }) => {
  await page.route(/\/(GetMessages|ListRepositories)$/, (route) => route.fulfill({ status: 503, json: { code: 'unavailable', message: 'OpenBao does not answer.' } }))
  await signIn(page, '/settings')
  await expect(line(page, 'Email')).toContainText(/(Off\.|The mail server)/)
  await expect(page.getByRole('button', { name: 'Download all settings' })).toBeVisible()
  for (const name of ['Messages', 'GitHub', 'Sign of life']) await expect(line(page, name)).toContainText('OpenBao does not answer.', { timeout: 20_000 })

  // A form says so too, and comes once there is an answer.
  for (const [address, field] of [['/settings/github', 'Token for private images'], ['/settings/sign-of-life', 'Address of the service']] as const) {
    await page.goto(address)
    const panel = page.getByRole('complementary', { name: 'Activity' })
    await expect(panel).toContainText('OpenBao does not answer.', { timeout: 20_000 })
    await expect(panel.getByRole('button', { name: 'Try again' })).toBeVisible()
    await expect(page.getByLabel(field)).toHaveCount(0)
  }
  await page.unroute(/\/(GetMessages|ListRepositories)$/)
  await page.getByRole('button', { name: 'Try again', exact: true }).click()
  await expect(page.getByLabel('Address of the service')).toBeVisible()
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
  await signIn(page, '/nodes/platform')
  await choose(page, 'Nodekeep', 'Check Nodekeep for new versions')
  const row = page.getByRole('row', { name: /^Nodekeep/ })
  await expect(row).toContainText('1.1.0 is there.')
  await expect(row.getByRole('link', { name: 'Release notes' })).toHaveAttribute('href', /\/releases\/tag\/v1\.1\.0$/)
  await page.getByRole('button', { name: 'Update Nodekeep' }).click()
  // There are no releases here, so the next step is not reached.
  const panel = await ended(page, 'Update Nodekeep to 1.1.0', { status: 'failed' })
  await expect(panel).toContainText('From 1.0.0 to 1.1.0.')
})
