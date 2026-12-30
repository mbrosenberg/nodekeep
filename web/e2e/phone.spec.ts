import { expect, test } from '@playwright/test'
import { ended, ok, scan, signIn } from './node'

test('restarts an app on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 500 })
  await signIn(page, '/apps')
  const restart = page.getByRole('button', { name: 'Restart Recipes' })
  await restart.click()
  await ended(page, 'Restart Recipes')
  // The list is where it was.
  await ok(page)
  await expect(restart).toBeInViewport()
  expect(await page.evaluate(() => window.scrollY)).toBeGreaterThan(0)
  await page.getByRole('button', { name: 'More' }).click()
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'History' }).click()
  await expect(page.getByRole('heading', { name: 'History' })).toBeVisible()
})

test('no page is wider than a phone', async ({ page }) => {
  await scan(page)
  for (const path of [
    '/', '/?days=30', '/apps', '/apps/photos', '/apps/photos/configuration', '/apps/photos/compose', '/apps/photos/versions', '/add-app',
    '/containers/photos-web', '/containers/photos-web/logs', '/containers/photos-web/terminal', '/platform', '/docker', '/docker/volumes', '/docker/volumes/photos_data', '/docker/volumes/photos_data/file', '/docker/unmanaged', '/add-app?container=wiki',
    '/secrets', '/secrets/access', '/secrets/reads', '/secrets/vault', '/secrets/add', '/secrets/edit?path=apps/photos&name=DB_PASSWORD', '/people', '/people/user-sam', '/add-person', '/start', '/routing', '/routing/address', '/routing/address?host=photos.home.example.dev', '/routing/domain', '/dns', '/firewall', '/firewall/blocked', '/firewall/rule', '/vpn', '/security', '/security?map=true', '/security/patches', '/security/place?id=%40node', '/security/cves', '/security/cves/CVE-2099-0101', '/security/accepted', '/security/hardening', '/security/hardening?state=all&open=["SSH and logins","Docker","docker-power"]', '/security/hardening?state=accepted', '/backups', '/backups/target', '/backups/photos', '/backups/photos/files', '/backups/photos/files?part=photos_data&path=albums', '/automation', '/automation/job', '/automation/playbooks', '/automation/playbook', '/nodes', '/nodes/system', '/nodes/add-key', '/nodes/services', '/nodes/services/ssh', '/nodes/storage', '/nodes/log', '/history', '/settings', '/settings/messages',
  ]) {
    await page.goto(path)
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
    await page.waitForLoadState('load')
    expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth), path).toBeLessThanOrEqual(0)
  }
})

test('shows all parts of a page on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await signIn(page, '/security/hardening')
  const tabs = page.getByRole('navigation', { name: 'Security' }).getByRole('link')
  await expect(tabs).toHaveCount(5)
  for (const tab of await tabs.all()) await expect(tab).toBeInViewport({ ratio: 1 })
})

test('has space for the words above the bar of the risk', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await scan(page)
  await page.goto('/security')
  const risk = page.getByRole('region', { name: 'Risk' })
  const words = risk.getByText(/^\d+ with all patches$/)
  await expect(words).toBeVisible()
  const [text, card] = [await words.boundingBox(), await risk.boundingBox()]
  if (!text || !card) throw new Error('The risk is not there')
  expect(text.x).toBeGreaterThan(card.x)
  expect(text.x + text.width).toBeLessThan(card.x + card.width)
})

test('shows the groups of the hardening on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await signIn(page, '/security/hardening')
  await page.getByRole('button', { name: 'Check the hardening' }).click()
  await ended(page, 'Check the hardening')
  await ok(page)
  await expect(page.getByRole('list', { name: 'Groups' }).getByRole('heading')).toHaveCount(7)
  expect(await page.evaluate(() => document.documentElement.scrollHeight)).toBeLessThan(1500)
  await page.getByRole('main').getByRole('button', { name: /^Docker/ }).click()
  await page.getByRole('button', { name: /^No container can harm the node/ }).click()
  await expect(page.getByText('Change its compose.yaml.').first()).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0)
})
