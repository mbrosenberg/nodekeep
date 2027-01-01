import { expect, test } from '@playwright/test'
import { ended, ok, panelOf, receipt, signIn } from './node'

test('gives an app a second address, changes it, and removes it', async ({ page }) => {
  await signIn(page, '/network/addresses')
  await page.getByRole('link', { name: 'Add address' }).click()
  await page.getByRole('combobox', { name: 'App', exact: true }).selectOption('Recipes')
  await page.getByRole('textbox', { name: 'Address' }).fill('cook.home.example.dev')
  await page.getByRole('radio', { name: 'Everyone who has an account' }).check()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add cook.home.example.dev')

  await ok(page)
  const row = page.getByRole('row', { name: /^cook\.home\.example\.dev/ })
  await expect(row).toContainText('Recipes')
  await expect(row).toContainText('Home only')
  await row.getByRole('link', { name: 'Change cook.home.example.dev' }).click()
  await page.getByRole('checkbox', { name: /^Reachable from the internet/ }).click()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Change cook.home.example.dev')

  await ok(page)
  await page.getByRole('button', { name: /^Internet/ }).click()
  await page.getByRole('button', { name: 'Remove cook.home.example.dev' }).click()
  await ended(page, 'Remove cook.home.example.dev')
  await ok(page)
  // The filter is still there.
  await expect(page.getByRole('button', { name: /^Internet/, pressed: true })).toBeVisible()
  await page.getByRole('button', { name: /^All/ }).click()
  await expect(page.getByRole('row', { name: /^photos/ })).toBeVisible()
  await expect(page.getByRole('row', { name: /^cook/ })).toHaveCount(0)
})

test('gives a device a name, and tests it', async ({ page }) => {
  await signIn(page, '/network/names')
  const add = page.getByRole('link', { name: 'Add name' })
  const panel = panelOf(page)
  await add.click()
  await expect(page).toHaveURL('/network/names/name')
  await expect(panel.getByRole('textbox', { name: 'Name', exact: true })).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(panel).toHaveCount(0)
  await expect(page).toHaveURL('/network/names')
  await expect(add).toBeFocused()

  await add.click()
  await panel.getByRole('textbox', { name: 'Name', exact: true }).fill('camera')
  await panel.getByRole('textbox', { name: 'Address of the device' }).fill('192.168.1.40')
  await panel.getByRole('button', { name: 'Save' }).click()
  // The list next to it has the name.
  await expect(page.getByRole('row', { name: /^camera\.home\.example\.dev/ })).toContainText('192.168.1.40')
  await receipt(page, 'Added')
  await expect(panel).toHaveCount(0)
  await add.click()
  await expect(panel.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue('')
  await panel.getByRole('button', { name: 'Cancel' }).click()
  await page.getByRole('textbox', { name: 'Name to test' }).fill('printer')
  await page.getByRole('button', { name: 'Test' }).click()
  await expect(page.getByRole('region', { name: 'Test a name' })).toContainText('192.168.1.31')
  await page.getByRole('button', { name: 'Remove camera.home.example.dev' }).click()
  await ended(page, 'Remove camera.home.example.dev')
})

test('gets the certificates over the DNS provider', async ({ page }) => {
  await signIn(page, '/network/domain')
  await page.getByRole('radio', { name: /over your DNS provider/ }).check()
  await page.getByRole('combobox', { name: 'DNS provider' }).selectOption('Cloudflare')
  await page.getByLabel('Token').fill('fake-dns-token')
  await page.getByRole('checkbox', { name: /to your router/ }).click()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Change the settings of the network')
  await page.goto('/network/domain')
  await expect(page.getByRole('region', { name: 'From the internet' })).toContainText('203.0.113.7')
})

test('says on one page only that the address of the node has changed', async ({ page }) => {
  await signIn(page)
  const note = page.getByText(/^The node has the address/)
  await expect(note).toBeVisible()
  await expect(page.getByRole('button', { name: 'Fix the address of the node' })).toBeVisible()
  for (const [path, region] of [['/network/names', 'Names at home'], ['/network/domain', 'From the internet']] as const) {
    await page.goto(path)
    await expect(page.getByRole('region', { name: region })).toBeVisible()
    await expect(note).toHaveCount(0)
  }
})

test('keeps an address and its buttons on one line each', async ({ page }) => {
  await signIn(page, '/network/addresses')
  const row = page.getByRole('row', { name: /^recipes/ })
  const top = async (name: string, role: 'link' | 'button') => {
    const box = await row.getByRole(role, { name }).boundingBox()
    return box ? box.y + box.height / 2 : 0
  }
  const change = await top('Change recipes.home.example.dev', 'link')
  expect(Math.abs((await top('Remove recipes.home.example.dev', 'button')) - change)).toBeLessThan(2)
  expect(Math.abs((await top('Open recipes.home.example.dev', 'link')) - change)).toBeLessThan(2)
  expect((await row.getByText('recipes.home.example.dev', { exact: true }).boundingBox())?.height).toBeLessThan(24)
})
