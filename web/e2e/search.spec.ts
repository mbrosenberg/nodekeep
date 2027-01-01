import { expect, test } from '@playwright/test'
import { ended, ok, scan, signIn } from './node'

test('goes to a page by its name', async ({ page }) => {
  await signIn(page)
  const search = page.getByRole('combobox', { name: 'Find or do' })
  await expect(search).toBeVisible()
  await page.keyboard.press('Control+k')
  await expect(search).toBeFocused()
  await search.fill('photos')
  await expect(page.getByRole('option', { name: 'Photos App' })).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/\/containers\/photos-/)

  await search.fill('harden')
  await page.getByRole('option', { name: 'Hardening Security' }).click()
  await expect(page).toHaveURL('/security/hardening')
  await search.fill('no such thing')
  await expect(page.getByText('Nothing has this name.')).toBeVisible()
})

test('finds what is on the node', async ({ page }) => {
  await scan(page)
  await page.goto('/')
  const search = page.getByRole('combobox', { name: 'Find or do' })
  const open = async (text: string, option: RegExp, url: string | RegExp) => {
    await search.fill(text)
    await page.getByRole('option', { name: option }).click()
    await expect(page).toHaveURL(url)
  }
  await open('photos.home', /Address$/, /\/routing\/address\?host=photos/)
  await open('db_pass', /^DB_PASSWORD Photos Secret$/, /\/secrets\/edit\?/)
  await open('alex@', /^Alex Example/, /\/people\//)
  await open('2099-0101', /^CVE-2099-0101/, '/security/cves/CVE-2099-0101')
  await open('openssl', /Package$/, '/security/cves?text=openssl')
  await open('example/photos', /Image$/, /\/docker\?text=/)
  await expect(page.getByRole('main').getByRole('row').filter({ hasText: 'example/photos' })).toHaveCount(1)
})

test('loads what it can find only once somebody looks for it', async ({ page }) => {
  await signIn(page, '/network/names')
  const calls: string[] = []
  page.on('request', (request) => calls.push(request.url().split('/').pop() ?? ''))
  await page.goto('/network/names')
  await page.waitForLoadState('load')
  await expect(page.getByRole('heading', { name: 'DNS', level: 1 })).toBeVisible()
  expect(calls).not.toContain('ListVulnerabilities')
  expect(calls).not.toContain('ListSecrets')
  await page.keyboard.press('Control+k')
  await expect.poll(() => calls).toContain('ListVulnerabilities')
  expect(calls).toContain('ListSecrets')
})

test('does what a button does', async ({ page }) => {
  await signIn(page, '/network/names')
  const search = page.getByRole('combobox', { name: 'Find or do' })
  await search.fill('start recipes')
  await expect(page.getByText('Nothing has this name.')).toBeVisible()
  await search.fill('restart recipes')
  await expect(page.getByRole('option', { name: /^Restart Recipes App/ })).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('Enter')
  await ended(page, 'Restart Recipes')
  await ok(page)
  await expect(page).toHaveURL('/network/names')
})

test('is in the menu on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await signIn(page)
  await page.getByRole('button', { name: 'More' }).click()
  const search = page.getByRole('combobox', { name: 'Find or do' })
  await search.fill('recipes')
  await page.getByRole('option', { name: 'Recipes App' }).click()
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
  await page.getByRole('combobox', { name: 'Find or do' }).fill('restart co')
  const options = page.getByRole('listbox', { name: 'Found' }).getByRole('option')
  await expect(options.first()).toHaveAttribute('aria-selected', 'true')
  const chosen = await options.first().innerText()
  release()
  await expect(options.first()).toHaveText(/^Restart CoreDNS/)
  await expect(options.and(page.locator('[aria-selected=true]'))).toHaveText(chosen, { useInnerText: true })
})
