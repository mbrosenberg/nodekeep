import { expect, type Page, test } from '@playwright/test'
import { ended, signIn } from './node'

const entries = ['Overview', 'Apps', 'Network', 'People', 'Secrets', 'Security', 'Backups', 'Automation', 'History', 'Storage', 'Nodes', 'Settings', 'Your apps']

test('has one menu, and says in it where the open page belongs', async ({ page }) => {
  await signIn(page)
  const menu = page.getByRole('navigation', { name: 'Main' })
  await expect(menu.getByRole('link')).toHaveText(entries)
  const current = menu.locator('[aria-current=page]')
  for (const [path, name] of [
    ['/', 'Overview'], ['/add-app', 'Apps'], ['/containers/photos-web', 'Apps'], ['/containers/traefik', 'Nodes'], ['/network/firewall/rule', 'Network'], ['/people/groups', 'People'], ['/secrets/add', 'Secrets'],
    ['/security/cves/CVE-2099-0101', 'Security'], ['/storage/files', 'Storage'], ['/nodes/services/ssh', 'Nodes'], ['/settings/email', 'Settings'],
  ] as const) {
    await page.goto(path)
    await expect(current, path).toHaveText(name)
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
    ['/security/accepted', '/security/cves?only=accepted'], ['/security/place?id=%40node', '/nodes/security'], ['/nodes/storage', '/storage'], ['/nodes/storage/move?volume=photos_data', '/storage/move?volume=photos_data'],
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
  await page.getByRole('button', { name: 'Stop Photos', exact: true }).click()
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
  await signIn(page, '/network/firewall')
  await page.getByRole('button', { name: 'Turn on the firewall' }).click()
  await expect(page.getByRole('button', { name: 'Keep', exact: true })).toBeVisible({ timeout: 20_000 })
  const note = page.getByText('“Turn the firewall on” waits for you')
  await expect(note).toHaveCount(0)
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Apps', exact: true }).click()
  await expect(note).toBeVisible()
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Your apps' }).click()
  await expect(page.getByRole('heading', { name: 'Your apps', level: 1 })).toBeVisible()
  await expect(note).toBeVisible()
  await page.getByRole('link', { name: 'Continue' }).click()
  await page.getByRole('button', { name: 'Cancel' }).click()
  await ended(page, 'Turn the firewall on', { status: 'canceled' })
  await page.goto('/start')
  await expect(page.getByRole('heading', { name: 'Your apps', level: 1 })).toBeVisible()
  await expect(note).toHaveCount(0)
})

/** Lets the node tell each page that connects about these runs, and then about nothing more. */
async function tell(page: Page, runs: () => object[]) {
  const envelope = (flags: number, content: object) => {
    const body = Buffer.from(JSON.stringify(content))
    const head = Buffer.alloc(5)
    head.writeUInt8(flags)
    head.writeUInt32BE(body.length, 1)
    return Buffer.concat([head, body])
  }
  await page.route('**/WatchEvents', (route) => route.fulfill({ contentType: 'application/connect+json', body: Buffer.concat([envelope(0, { runs: runs() }), envelope(2, {})]) }))
}
const steps = ['STEP_STATUS_DONE', 'STEP_STATUS_DONE', 'STEP_STATUS_RUNNING', 'STEP_STATUS_PENDING', 'STEP_STATUS_PENDING'].map((status) => ({ title: 'Step', status }))
const running = (id: string, title: string, more = {}) => ({ id, title, status: 'RUN_STATUS_RUNNING', steps, ...more })

test('says in the bar what goes on, and leads there', async ({ page }) => {
  let runs: object[] = []
  await tell(page, () => runs)
  await signIn(page, '/apps')
  const bar = page.getByRole('banner')
  await expect(bar.getByRole('link', { name: 'Activity', exact: true })).toHaveAttribute('href', '/history')
  runs = [running('abc', 'Update Photos'), running('def', 'Scan Photos', { parentRunId: 'abc' }), running('ghi', 'Back up everything', { status: 'RUN_STATUS_SUCCEEDED' })]
  await expect(bar.getByRole('link', { name: 'Activity: Update Photos Step 3 of 5' })).toHaveAttribute('href', '/runs/abc')
  runs = [running('abc', 'Update Photos'), running('ghi', 'Back up everything')]
  await expect(bar.getByRole('link', { name: 'Activity: 2 running' })).toHaveAttribute('href', '/history')
  runs = []
  await expect(bar.getByRole('link', { name: 'Activity', exact: true })).toBeVisible()
  await page.setViewportSize({ width: 390, height: 844 })
  await expect(page.getByRole('link', { name: /^Activity/ })).toHaveCount(0)
  runs = [running('abc', 'Update Photos')]
  const line = page.getByRole('link', { name: 'Activity: Update Photos Step 3 of 5' })
  await expect(line).toBeInViewport({ ratio: 1 })
  // It is above the menu too, and closes it.
  const sheet = page.getByRole('dialog', { name: 'Menu' })
  await page.getByRole('button', { name: 'Menu' }).click()
  await expect(sheet).toBeVisible()
  await line.click()
  await expect(page).toHaveURL('/runs/abc')
  await expect(sheet).toHaveCount(0)
  await page.getByRole('button', { name: 'Menu' }).click()
  await page.goBack()
  await expect(page).toHaveURL('/apps')
  await expect(sheet).toHaveCount(0)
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
  await expect(sheet.getByRole('link')).toHaveText(entries)
  await expect(sheet.locator('[aria-current=page]')).toHaveText('Network')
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
