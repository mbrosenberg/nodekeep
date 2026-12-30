import { expect, test } from '@playwright/test'
import { agree, ended, ok, signIn } from './node'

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
  await agree(page, 'Remove Robin Example?')
  await ended(page, 'Remove Robin Example')
  await ok(page)
  await expect(people.getByRole('row').filter({ hasText: 'Alex Example' })).toBeVisible()
  await expect(people.getByRole('row').filter({ hasText: 'Robin Example' })).toHaveCount(0)
})

test('adds a group, and lets it open an address', async ({ page }) => {
  await signIn(page, '/people')
  await page.getByRole('textbox', { name: 'Name of a new group' }).fill('Friends')
  await page.getByRole('button', { name: 'Add group' }).click()
  await ended(page, 'Add the group Friends')

  await page.goto('/routing/address?host=photos.home.example.dev')
  await page.getByRole('checkbox', { name: 'Friends' }).check()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Change photos.home.example.dev')
  await page.getByRole('button', { name: 'Undo' }).click()
  await ended(page, 'Undo: Change photos.home.example.dev')

  await page.goto('/people')
  await page.getByRole('button', { name: 'Remove Friends' }).click()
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
