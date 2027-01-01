import { expect, test } from '@playwright/test'
import { ended, find, ok, scan, signIn } from './node'

test('goes to a page by its name', async ({ page }) => {
  await signIn(page)
  const search = page.getByRole('combobox', { name: 'Find or do' })
  await expect(page.getByRole('button', { name: 'Find or do' })).toBeVisible()
  await expect(search).toHaveCount(0)
  await page.keyboard.press('Control+k')
  await expect(search).toBeFocused()
  await search.fill('photos')
  await expect(page.getByRole('option', { name: 'Photos App', exact: true })).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/\/containers\/photos-/)

  await expect(search).toHaveCount(0)
  await page.keyboard.press('/')
  await expect(search).toHaveValue('')
  await search.fill('harden')
  await page.getByRole('option', { name: 'Hardening Security' }).click()
  await expect(page).toHaveURL('/security/hardening')
  await find(page, 'no such thing')
  await expect(page.getByText('Nothing has this name.')).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(search).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Find or do' })).toBeFocused()
})

test('sorts what it finds into places, actions, and logs', async ({ page }) => {
  await signIn(page)
  await find(page, 'photos')
  const found = page.getByRole('listbox', { name: 'Found' })
  await expect(found.getByRole('group', { name: 'Places' }).getByRole('option', { name: 'Photos App' })).toBeVisible()
  await found.getByRole('group', { name: 'Logs' }).getByRole('option', { name: 'Log of Photos App' }).click()
  await expect(page).toHaveURL('/apps/photos/logs')
  await find(page, 'restart')
  await expect(found.getByRole('group').first()).toHaveAccessibleName('Actions')
})

test('leaves a slash to the field that somebody writes in', async ({ page }) => {
  await signIn(page, '/history')
  const field = page.getByRole('searchbox', { name: 'Find in the history' })
  await field.press('/')
  await expect(field).toHaveValue('/')
  await expect(page.getByRole('combobox', { name: 'Find or do' })).toHaveCount(0)
})

test('finds what is on the node', async ({ page }) => {
  await scan(page)
  await page.goto('/')
  const open = async (text: string, option: RegExp, url: string | RegExp) => {
    await find(page, text)
    await page.getByRole('option', { name: option }).first().click()
    await expect(page).toHaveURL(url)
  }
  await open('photos.home', /Address$/, /\/network\/address\?host=photos/)
  await open('db_pass', /^DB_PASSWORD Photos Secret$/, /\/secrets\?open=apps%2Fphotos%2FDB_PASSWORD/)
  await open('alex@', /^Alex Example/, /\/people\//)
  await open('2099-0101', /^CVE-2099-0101/, '/security/cves?open=CVE-2099-0101')
  await open('openssl', /Package$/, '/security/cves?text=openssl')
  await open('example/photos', /Image$/, /\/storage\/images\?text=/)
  await expect(page.getByRole('main').getByRole('row').filter({ hasText: 'example/photos:2.4.0' })).toHaveCount(1)
})

test('loads what it can find only once somebody looks for it', async ({ page }) => {
  await signIn(page, '/network/names')
  const calls: string[] = []
  page.on('request', (request) => calls.push(request.url().split('/').pop() ?? ''))
  await page.goto('/network/names')
  await page.waitForLoadState('load')
  await expect(page.getByRole('heading', { name: 'Network', level: 1 })).toBeVisible()
  expect(calls).not.toContain('ListVulnerabilities')
  expect(calls).not.toContain('ListSecrets')
  await page.keyboard.press('Control+k')
  await expect.poll(() => calls).toContain('ListVulnerabilities')
  expect(calls).toContain('ListSecrets')
})

test('does what a button does', async ({ page }) => {
  await signIn(page, '/network/names')
  await find(page, 'start recipes')
  await expect(page.getByText('Nothing has this name.')).toBeVisible()
  await page.getByRole('combobox', { name: 'Find or do' }).fill('restart recipes')
  await expect(page.getByRole('option', { name: /^Restart Recipes App/ })).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('Enter')
  await ended(page, 'Restart Recipes')
  await ok(page)
  await expect(page).toHaveURL('/network/names')
})

test('is at the bottom of a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await signIn(page)
  const search = page.getByRole('combobox', { name: 'Find or do' })
  await find(page, 'recipes')
  await page.getByRole('option', { name: 'Recipes App', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Recipes', level: 1 })).toBeVisible()
  await expect(search).toBeHidden()
  await page.keyboard.press('Control+k')
  await expect(search).toBeFocused()
})

test('does what is chosen, also if something better comes later', async ({ page }) => {
  await signIn(page)
  let release = () => {}
  const held = new Promise<void>((resolve) => (release = resolve))
  await page.route('**/ListWorkloads', async (route) => {
    await held
    await route.continue()
  })
  await page.goto('/network/names')
  await find(page, 'restart co')
  const options = page.getByRole('listbox', { name: 'Found' }).getByRole('option')
  await expect(options.first()).toHaveAttribute('aria-selected', 'true')
  const chosen = await options.first().innerText()
  release()
  await expect(options.first()).toHaveText(/^Restart CoreDNS/)
  await expect(options.and(page.locator('[aria-selected=true]'))).toHaveText(chosen, { useInnerText: true })
})
