import { expect, test } from '@playwright/test'
import { choose, ended, panelOf, signIn, tell } from './node'

const entries = ['Overview', 'Apps', 'Network', 'People', 'Secrets', 'Security', 'Backups', 'Automation', 'History', 'Storage', 'Nodes', 'Settings', 'Your apps']
/** An entry can have a sign, which has words of its own. */
const named = (name: string) => new RegExp(`^${name}( \\(.+\\))?$`)

test('has one menu, and says in it where the open page belongs', async ({ page }) => {
  await signIn(page)
  const menu = page.getByRole('navigation', { name: 'Main' })
  await expect(menu.getByRole('link')).toHaveText(entries.map(named))
  const current = menu.locator('[aria-current=page]')
  for (const [path, name] of [
    ['/', 'Overview'], ['/add-app', 'Apps'], ['/containers/photos-web', 'Apps'], ['/containers/traefik', 'Nodes'], ['/network/firewall/rule', 'Network'], ['/people/groups', 'People'], ['/secrets/add', 'Secrets'],
    ['/security/cves?open=CVE-2099-0101', 'Security'], ['/storage/files', 'Storage'], ['/nodes/services?open=ssh', 'Nodes'], ['/settings/email', 'Settings'],
  ] as const) {
    await page.goto(path)
    await expect(current, path).toHaveText(named(name))
  }
})

test('leads from every old address to the new place', async ({ page }) => {
  await signIn(page)
  for (const [old, now] of [
    ['/platform', '/nodes/platform'], ['/docker', '/storage/images'], ['/docker?text=photos', '/storage/images?text=photos'], ['/docker/volumes', '/storage/volumes'], ['/docker/unmanaged', '/apps#not-managed'],
    ['/files', '/storage/files'], ['/files?app=photos', '/storage/files?app=photos'], ['/files/text?volume=recipes_data', '/storage/files/text?volume=recipes_data'],
    ['/routing', '/network/addresses'], ['/routing/address?host=photos.home.example.dev', '/network/address?host=photos.home.example.dev'], ['/routing/domain', '/network/domain'], ['/dns', '/network/names'],
    ['/firewall', '/network/firewall'], ['/firewall/blocked', '/network/firewall#blocked'], ['/firewall/rule', '/network/firewall/rule'], ['/vpn', '/network/vpn'],
    ['/secrets/access', '/apps'], ['/secrets/reads', '/history?show=secrets'], ['/secrets/vault', '/containers/openbao'],
    ['/security/accepted', '/security/cves?only=accepted'], ['/security/place?id=%40node', '/nodes/security'], ['/security/cves/CVE-2099-0101', '/security/cves?open=CVE-2099-0101'], ['/nodes/storage', '/storage'], ['/nodes/services/ssh', '/nodes/services?open=ssh'], ['/nodes/storage/move?volume=photos_data', '/storage/move?volume=photos_data'],
  ] as const) {
    await page.goto(old)
    await expect(page, old).toHaveURL(now)
    await expect(page.getByRole('heading', { level: 1 }), old).toBeVisible()
    await expect(page.getByText('There is no such page'), old).toHaveCount(0)
  }
  // The old address is no stop on the way back.
  await page.goto('/apps')
  await page.goto('/vpn')
  await expect(page).toHaveURL('/network/vpn')
  await page.goBack()
  await expect(page).toHaveURL('/apps')
})

test('shows the apps to an administrator without the menu, and leads back', async ({ page }) => {
  await signIn(page)
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Your apps' }).click()
  await expect(page.getByRole('heading', { name: 'Your apps', level: 1 })).toBeVisible()
  await expect(page.getByRole('navigation')).toHaveCount(0)
  await page.getByRole('link', { name: 'Nodekeep' }).click()
  await expect(page.getByRole('heading', { name: 'Overview', level: 1 })).toBeVisible()
})

test('says on an open page of somebody that an app is stopped, and that it runs again', async ({ page, browser }) => {
  const other = await browser.newContext()
  const sam = await other.newPage()
  await sam.clock.install()
  await signIn(sam, '/start', 'Sam Example')
  const link = sam.getByRole('link', { name: /Photos/ })
  await expect(link).toBeVisible()
  await signIn(page, '/apps')
  await choose(page, 'Photos', 'Stop Photos')
  await ended(page, 'Stop Photos')
  // Nobody tells the page of Sam, so it asks every 15 seconds.
  await sam.clock.fastForward('00:15')
  await expect(sam.getByRole('listitem').filter({ hasText: 'Photos' })).toContainText('Stopped today')
  await expect(link).toHaveCount(0)
  await page.goto('/apps')
  await page.getByRole('button', { name: 'Start Photos', exact: true }).click()
  await ended(page, 'Start Photos')
  await sam.clock.fastForward('00:15')
  await expect(link).toBeVisible()
  await other.close()
})

test('leads back to a run that waits, also from the apps', async ({ page }) => {
  // The panel stands next to the page here, and not over it.
  await page.setViewportSize({ width: 1500, height: 900 })
  await signIn(page, '/network/firewall')
  await page.getByRole('button', { name: 'Turn on the firewall' }).click()
  await expect(page.getByRole('button', { name: 'Keep', exact: true })).toBeVisible({ timeout: 20_000 })
  const question = panelOf(page).getByRole('group', { name: 'Do this page, your apps, and SSH still work?' })
  const menu = page.getByRole('navigation', { name: 'Main' })
  await page.getByRole('button', { name: 'Close the panel' }).click()
  await expect(question).toHaveCount(0)
  await menu.getByRole('link', { name: 'Apps', exact: true }).click()
  await expect(question).toBeVisible()
  // It stays there, whatever else the panel shows.
  await panelOf(page).getByRole('button', { name: 'Activity' }).click()
  await expect(panelOf(page).getByRole('region', { name: 'Running' })).toBeVisible()
  await expect(question).toContainText('Turn the firewall on')
  await choose(page, 'Recipes', 'Restart Recipes')
  await expect(panelOf(page).getByRole('heading', { name: 'Restart Recipes', level: 2 })).toBeVisible()
  await expect(question).toBeVisible()
  await expect(question.getByRole('button', { name: 'Keep', exact: true })).toBeVisible()
  // Whoever comes back with another address has it at once.
  await page.goto('/people')
  await expect(question).toBeVisible()
  await menu.getByRole('link', { name: 'Your apps' }).click()
  await expect(page.getByRole('heading', { name: 'Your apps', level: 1 })).toBeVisible()
  // There is no panel, so the page asks by itself.
  await expect(page.getByText(/Turn the firewall on\. It goes back in/)).toBeVisible()
  const undo = page.getByRole('button', { name: 'Undo Turn the firewall on' })
  await undo.click()
  await expect(undo).toHaveCount(0)
  await page.goto('/network/firewall')
  await expect(page.getByRole('button', { name: 'Turn on the firewall' })).toBeVisible()
})

const steps = ['STEP_STATUS_DONE', 'STEP_STATUS_DONE', 'STEP_STATUS_RUNNING', 'STEP_STATUS_PENDING', 'STEP_STATUS_PENDING'].map((status) => ({ title: 'Step', status }))
const running = (id: string, title: string, more = {}) => ({ id, title, status: 'RUN_STATUS_RUNNING', steps, ...more })

test('says in the bar what goes on, and shows it in the panel', async ({ page }) => {
  let runs: object[] = []
  await tell(page, () => runs)
  await page.route('**/StreamRun', (route) => route.abort())
  await signIn(page, '/apps')
  const bar = page.getByRole('banner')
  const panel = panelOf(page)
  const all = bar.getByRole('button', { name: 'Activity', exact: true })
  await all.click()
  await expect(panel).toContainText('Nothing runs.')
  await page.keyboard.press('Escape')
  await expect(panel).toHaveCount(0)
  runs = [running('abc', 'Update Photos'), running('def', 'Scan Photos', { parentRunId: 'abc' })]
  await bar.getByRole('button', { name: 'Activity: Update Photos Step 3 of 5' }).click()
  await expect(panel.getByRole('heading', { name: 'Update Photos' })).toBeVisible()
  await expect(page).toHaveURL('/apps?run=abc')
  await page.getByRole('button', { name: 'Close the panel' }).click()
  runs = [running('abc', 'Update Photos'), running('ghi', 'Back up everything')]
  await bar.getByRole('button', { name: 'Activity: 2 running' }).click()
  await expect(panel.getByRole('region', { name: 'Running' }).getByRole('listitem')).toHaveCount(2)
  await expect(panel.getByRole('link', { name: 'Show all in History' })).toHaveAttribute('href', '/history')
  await page.keyboard.press('Escape')
  runs = []
  await expect(all).toBeVisible()

  await page.setViewportSize({ width: 390, height: 844 })
  const line = page.getByRole('button', { name: 'Activity: Update Photos Step 3 of 5' })
  await expect(line).toHaveCount(0)
  runs = [running('abc', 'Update Photos')]
  await expect(line).toBeInViewport({ ratio: 1 })
  // It is above the menu too, and closes it.
  const menu = page.getByRole('dialog', { name: 'Menu' })
  await page.getByRole('button', { name: 'Menu' }).click()
  await expect(menu).toBeVisible()
  await line.click()
  await expect(panel.getByRole('heading', { name: 'Update Photos' })).toBeVisible()
  await expect(menu).toHaveCount(0)
  await page.keyboard.press('Escape')
  await expect(panel).toHaveCount(0)
  await expect(page).toHaveURL('/apps')
})

test('has the menu in a sheet on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await signIn(page, '/network/firewall')
  const bottom = page.getByRole('navigation', { name: 'Phone' })
  const button = bottom.getByRole('button', { name: 'Menu' })
  const sheet = page.getByRole('dialog', { name: 'Menu' })
  await expect(page.getByRole('navigation', { name: 'Main' })).toHaveCount(0)
  await button.click()
  await expect(button).toHaveAttribute('aria-expanded', 'true')
  await expect(sheet.getByRole('link')).toHaveText(entries.map(named))
  await expect(sheet.locator('[aria-current=page]')).toHaveText(named('Network'))
  await expect(bottom).toBeInViewport({ ratio: 1 })
  await page.keyboard.press('Escape')
  await expect(sheet).toHaveCount(0)
  await expect(button).toBeFocused()
  await button.click()
  await page.mouse.click(195, 20)
  await expect(sheet).toHaveCount(0)
  await button.click()
  await sheet.getByRole('link', { name: 'Nodes' }).click()
  await expect(sheet).toHaveCount(0)
  await expect(page).toHaveURL('/nodes')
  await button.click()
  const signOut = sheet.getByRole('button', { name: 'Sign out' })
  await signOut.scrollIntoViewIfNeeded()
  await signOut.click()
  await expect(page.getByRole('link', { name: 'Sign in with passkey' })).toBeVisible()
})

test('leads to the page above on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await signIn(page, '/containers/photos-web')
  await page.getByRole('link', { name: 'Back to Photos' }).click()
  await expect(page).toHaveURL('/apps/photos')
  // Until the page is there, another link stands in for its own.
  await expect(page.getByRole('heading', { level: 1, name: 'Photos' })).toBeVisible()
  await page.getByRole('link', { name: 'Back to Apps' }).click()
  await expect(page).toHaveURL('/apps')
  await page.getByRole('link', { name: 'Back to Overview' }).click()
  await expect(page).toHaveURL('/')
  await expect(page.getByRole('link', { name: /^Back to/ })).toHaveCount(0)
})
