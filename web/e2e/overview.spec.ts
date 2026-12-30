import { expect, test } from '@playwright/test'
import { scan, signIn } from './node'

test('shows the state of the node, and leads to what is behind it', async ({ page }) => {
  await scan(page)
  await page.goto('/')
  const main = page.getByRole('main')
  await expect(main.getByRole('link', { name: /^Containers/ })).toContainText(/\d+ of \d+/)
  await expect(main.getByRole('link', { name: /^Patches/ })).toContainText('containers')

  // The addresses of apps are behind the proxy.
  const exposure = page.getByRole('region', { name: 'Exposure' })
  await expect(exposure.getByRole('link', { name: /Traefik Port 80, 443/ })).toBeVisible()
  await exposure.getByRole('link', { name: /^Photos/ }).click()
  await expect(page.getByRole('heading', { name: 'Photos', level: 1 })).toBeVisible()

  await page.goto('/')
  await expect(page.getByRole('region', { name: 'What changed' }).getByText('Scan everything').first()).toBeVisible()
  await main.getByRole('link', { name: /^Risk/ }).click()
  await expect(page).toHaveURL('/security')
})

test('shows how busy the node was over a longer time', async ({ page }) => {
  await signIn(page)
  const load = page.getByRole('region', { name: 'Load' })
  await expect(load.getByRole('button', { name: '24 hours' })).toHaveAttribute('aria-pressed', 'true')
  await load.getByRole('button', { name: '30 days' }).click()
  await expect(page).toHaveURL('/?days=30')
  // The first and the last day below both charts.
  await expect(load.getByText(/^\d+ [A-Z][a-z]+$/)).toHaveCount(4)
  await expect(load.getByRole('img', { name: /^CPU: now / })).toBeVisible()
  await page.reload()
  await expect(load.getByRole('button', { name: '30 days' })).toHaveAttribute('aria-pressed', 'true')
})

test('warns of a disk that is nearly full, and leads to what uses it', async ({ page }) => {
  let used = 95
  await page.route('**/GetLoad', async (route) => {
    const response = await route.fetch()
    await route.fulfill({ response, json: { ...(await response.json()), cpuPercent: 12, memoryUsedBytes: '40', memoryTotalBytes: '100', diskUsedBytes: String(used), diskTotalBytes: '100' } })
  })
  let removable: object[] = []
  await page.route('**/GetStorage', async (route) => {
    const response = await route.fetch()
    await route.fulfill({ response, json: { ...(await response.json()), removable } })
  })
  await signIn(page)
  const bar = page.getByRole('banner')
  const main = page.getByRole('main')
  const note = main.getByText('The disk is nearly full')
  await expect(note).toBeVisible()
  await expect(main.getByRole('link', { name: 'Show what uses the disk' })).toBeVisible()
  await expect(main.getByText('Remove what nobody needs')).toBeVisible()
  await expect(main.getByRole('button', { name: 'Clean up the node' })).toHaveCount(0)
  removable = [{ title: 'Images that nobody uses', sizeBytes: '5' }]
  await page.reload()
  await expect(main.getByRole('button', { name: 'Clean up the node' })).toBeVisible()
  await expect(bar.getByText('nearly full')).toHaveCount(1)
  await bar.getByRole('link', { name: 'DISK 95 % nearly full' }).click()
  await expect(page).toHaveURL('/nodes/storage')

  used = 60
  await page.goto('/')
  await expect(bar.getByRole('link', { name: 'DISK 60 %', exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Load' })).toBeVisible()
  await expect(note).toHaveCount(0)
})

test('hides the first steps', async ({ page }) => {
  await signIn(page)
  const steps = page.getByRole('region', { name: 'First steps' })
  await expect(steps.getByText('Add a second passkey')).toBeVisible()
  await expect(steps.getByText('Add your first app')).toHaveCount(0)
  await steps.getByRole('button', { name: 'Hide the first steps' }).click()
  await expect(steps).toHaveCount(0)
  await page.reload()
  await expect(page.getByRole('region', { name: 'Exposure' })).toBeVisible()
  await expect(steps).toHaveCount(0)
})

test('goes to a page by its name', async ({ page }) => {
  await signIn(page)
  const search = page.getByRole('combobox', { name: 'Go to' })
  await expect(search).toBeVisible()
  await page.keyboard.press('Control+k')
  await expect(search).toBeFocused()
  await search.fill('photos')
  await expect(page.getByRole('option', { name: 'Photos App' })).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('ArrowDown')
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/\/containers\/photos-/)

  await search.fill('harden')
  await page.getByRole('option', { name: /^Hardening/ }).click()
  await expect(page).toHaveURL('/security/hardening')
  await search.fill('no such thing')
  await expect(page.getByText('Nothing has this name.')).toBeVisible()
})
