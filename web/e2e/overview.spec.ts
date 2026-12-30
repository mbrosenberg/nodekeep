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
