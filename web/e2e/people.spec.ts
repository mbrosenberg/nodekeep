import { expect, test } from '@playwright/test'
import { choose, ended, ok, panelOf, signIn, undo } from './node'

test('adds a person with a link for the first passkey', async ({ page }) => {
  await signIn(page, '/people')
  const people = page.getByRole('table', { name: 'People' })
  await expect(people.getByRole('row').filter({ hasText: 'Alex Example' })).toContainText('Administrators, Family')
  await expect(people.getByRole('link', { name: /Alex Example/ })).toHaveCount(1)

  await page.getByRole('link', { name: 'Add person' }).click()
  await page.getByRole('textbox', { name: 'Name', exact: true }).fill('Robin Example')
  await page.getByRole('textbox', { name: 'Email address' }).fill('robin@example.com')
  await page.getByRole('checkbox', { name: /^Family/ }).check()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add Robin Example')
  await expect(page.getByRole('img', { name: 'The link for the camera of a phone' })).toBeVisible()
  await expect(page.getByText(/^https:\/\/id\.home\.example\.dev\/lc\//)).toBeVisible()

  await ok(page)
  await expect(people.getByRole('row').filter({ hasText: 'Robin Example' })).toContainText('no passkey yet')
  await people.getByRole('link', { name: 'Robin Example', exact: true }).click()
  await page.getByRole('checkbox', { name: /^Blocked/ }).check()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Change Robin Example')

  await ok(page)
  await expect(people.getByRole('row').filter({ hasText: 'Robin Example' })).toContainText('blocked')
  await people.getByRole('link', { name: 'Robin Example', exact: true }).click()
  await page.getByRole('button', { name: 'Remove Robin Example' }).click()
  await ended(page, 'Remove Robin Example')
  await ok(page)
  await expect(people.getByRole('row').filter({ hasText: 'Alex Example' })).toBeVisible()
  const tab = page.getByRole('navigation', { name: 'People' }).getByRole('link', { name: /^People/ })
  const removed = people.getByRole('row').filter({ hasText: 'Robin Example' })
  await expect(tab).toHaveText(/^People 2( \(.+\))?$/)
  await expect(removed).toContainText(/Removed\. Kept until \d+ \w+/)
  await expect(removed.getByRole('link')).toHaveCount(0)
  await removed.getByRole('button', { name: 'Undo Robin Example' }).click()
  await ended(page, 'Bring back Robin Example')
  await ok(page)
  await expect(tab).toHaveText(/^People 3( \(.+\))?$/)
  await expect(people.getByRole('link', { name: 'Robin Example', exact: true })).toBeVisible()
  await expect(removed).toContainText('blocked')
})

test('adds a group, and lets it open an address', async ({ page }) => {
  await signIn(page, '/people/groups')
  await page.getByRole('link', { name: 'Add group' }).click()
  await panelOf(page).getByRole('textbox', { name: 'Name' }).fill('Friends')
  await panelOf(page).getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add the group Friends')

  await page.goto('/network/address?host=photos.home.example.dev')
  await page.getByRole('checkbox', { name: 'Friends' }).check()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Change photos.home.example.dev')
  await undo(page)
  await ended(page, 'Undo: Change photos.home.example.dev')

  await page.goto('/people/groups')
  await choose(page, 'Friends', 'Remove Friends')
  await ended(page, 'Remove the group Friends')
})

test('shows nothing but apps to people who are no administrators', async ({ page }) => {
  await signIn(page, '/security', 'Sam Example')
  await expect(page.getByRole('heading', { name: 'Your apps' })).toBeVisible()
  await expect(page.getByRole('link', { name: /Photos/ })).toHaveAttribute('href', 'https://photos.home.example.dev')
  await expect(page.getByRole('navigation')).toHaveCount(0)
  await page.getByRole('button', { name: 'Sign out' }).click()
  await expect(page.getByRole('link', { name: 'Sign in with passkey' })).toBeVisible()
})

test('warns about a new device, and signs it out at once', async ({ page, browser }) => {
  await signIn(page, '/people')
  const other = await browser.newContext({ userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7; rv:147.0) Gecko/20100101 Firefox/147.0', extraHTTPHeaders: { 'X-Forwarded-For': '203.0.113.24' } })
  const stranger = await other.newPage()
  await signIn(stranger, '/people')

  await page.getByRole('link', { name: 'Alex Example', exact: true }).click()
  await expect(page.getByText('A device that nobody has seen before signed in').first()).toBeVisible()
  await expect(page.getByText(/Firefox on macOS, from 203\.0\.113\.24 on the internet, today/)).toBeVisible()
  const devices = page.getByRole('table', { name: 'Signed in now' })
  const row = devices.getByRole('row').filter({ hasText: 'Firefox on macOS' })
  await expect(row).toContainText('New device')
  await expect(row).toContainText('Last used today')
  await expect(devices.getByRole('row').filter({ hasText: 'This device' })).toHaveCount(1)

  await page.getByRole('button', { name: 'That was me Firefox on macOS' }).click()
  await ended(page, 'Accept a device of Alex Example')
  await ok(page)
  await expect(row).toContainText('Seen since today')

  await row.getByRole('button', { name: 'Sign out' }).click()
  await ended(page, 'Sign out a device of Alex Example')
  // The other browser has not asked for anything since then.
  await expect(stranger.getByRole('link', { name: 'Sign in with passkey' })).toBeVisible()
  await ok(page)
  await expect(row).toHaveCount(0)
  await expect(devices.getByRole('row').filter({ hasText: 'This device' })).toHaveCount(1)
  await other.close()
})

test('says that a tunnel leads to an address for home', async ({ page }) => {
  await signIn(page, '/network/addresses')
  await expect(page.getByRole('row').filter({ hasText: 'photos.home.example.dev' })).toContainText('Refused a tunnel')
  await page.getByRole('link', { name: 'Change photos.home.example.dev' }).click()
  await expect(page.getByText(/^Somebody came through a tunnel/)).toBeVisible()
  // Nodekeep itself has another page for that.
  await page.goto('/network/addresses')
  await page.getByRole('link', { name: 'Change id.home.example.dev' }).click()
  await expect(page.getByText(/A container of this node asked for the address of Pocket ID/)).toBeVisible()
  await expect(page.getByRole('checkbox', { name: 'Open Nodekeep from the internet' })).toBeVisible()
})
