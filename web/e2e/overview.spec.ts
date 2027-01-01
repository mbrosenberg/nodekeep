import { expect, type Page, test } from '@playwright/test'
import { choose, receipt, scan, signIn } from './node'

/** The line of an area. */
const line = (page: Page, area: string) => page.getByRole('list', { name: 'Now' }).getByRole('listitem').filter({ has: page.getByRole('link', { name: new RegExp(`${area}$`) }) })
const menu = (page: Page, name: RegExp) => page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name })

/** Changes what the node says about its areas. */
const pretend = (page: Page, change: (all: Record<string, object>) => object) =>
  page.route('**/GetOverview', async (route) => {
    const response = await route.fetch()
    const all = await response.json()
    await route.fulfill({ response, json: { ...all, ...change(all) } })
  })

test('says how each area is, and leads there', async ({ page }) => {
  await scan(page)
  await page.goto('/')
  await expect(page.getByRole('list', { name: 'Now' }).getByRole('heading')).toHaveText([/Apps$/, /Network$/, /People$/, /Secrets$/, /Security$/, /Backups$/, /Automation$/, /Storage$/, /Nodes$/])
  await expect(line(page, 'Security')).toContainText(/Risk \d+/)
  await expect(line(page, 'Secrets')).toContainText(/\d+ secrets?/)
  await expect(page.getByRole('region', { name: 'What changed' }).getByText('Scan everything').first()).toBeVisible()
  await line(page, 'Security').getByRole('link', { name: /Security$/ }).click()
  await expect(page).toHaveURL('/security')
})

test('shows the last 24 hours with what has happened', async ({ page }) => {
  await scan(page)
  await page.goto('/')
  const day = page.getByRole('region', { name: 'The last 24 hours' })
  await expect(day.getByRole('img', { name: /in the last 24 hours: now \d+ %/ })).toBeVisible()
  const event = day.getByRole('link', { name: /^Scan everything \d\d:\d\d/ }).first()
  await event.focus()
  await expect(event).toContainText('Alex Example')
  await event.press('Enter')
  await expect(page).toHaveURL(/\/history\?open=/)
  await expect(page.getByRole('button', { name: 'Details: Scan everything', expanded: true })).toBeVisible()
})

test('the load over a longer time is at the node', async ({ page }) => {
  await signIn(page, '/nodes')
  const load = page.getByRole('region', { name: 'Load' })
  await expect(load.getByRole('button', { name: '24 hours' })).toHaveAttribute('aria-pressed', 'true')
  await load.getByRole('button', { name: '30 days' }).click()
  await expect(page).toHaveURL('/nodes?days=30')
  // The first and the last day below both charts.
  await expect(load.getByText(/^\d+ [A-Z][a-z]+$/)).toHaveCount(4)
  await expect(load.getByRole('img', { name: /^CPU: now / })).toBeVisible()
  // The address from before leads there too.
  await page.goto('/?days=30')
  await expect(page).toHaveURL('/nodes?days=30')
  await expect(load.getByRole('button', { name: '30 days' })).toHaveAttribute('aria-pressed', 'true')
})

test('a full disk says how much a clean-up frees', async ({ page }) => {
  let full = true
  await pretend(page, () => ({
    storage: full
      ? { fileSystems: 1, path: '/', usedBytes: '91', totalBytes: '100', removableBytes: '4', problems: [{ kind: 'HEALTH_PROBLEM_KIND_DISK_FULL', title: 'The system disk is nearly full', subjects: ['/'] }] }
      : { fileSystems: 1, path: '/', usedBytes: '40', totalBytes: '100' },
  }))
  await signIn(page)
  const storage = line(page, 'Storage')
  await expect(storage).toContainText('The disk is 91 % full. Clean up frees 4 B that nobody needs.')
  await expect(storage.getByRole('meter', { name: 'Used' })).toHaveAttribute('aria-valuetext', '91 %, and 87 % afterwards')
  await expect(storage.getByRole('button', { name: 'Clean up the node' })).toBeVisible()
  await menu(page, /^Storage \(have a look\)$/).click()
  await expect(page.getByRole('navigation', { name: 'Storage' }).getByRole('link', { name: 'Disks (have a look)' })).toBeVisible()

  full = false
  await page.goto('/')
  await expect(storage).toContainText('The disk is 40 % full.')
  await expect(storage.getByRole('button')).toHaveCount(0)
  await expect(menu(page, /^Storage$/)).toBeVisible()
})

test('a disk that is about to fail helps to save the data', async ({ page }) => {
  await pretend(page, () => ({
    storage: { fileSystems: 2, path: '/', usedBytes: '40', totalBytes: '100', problems: [{ kind: 'HEALTH_PROBLEM_KIND_DISK_FAILS', title: 'The disk “Media” is about to fail', text: 'It reports 214 damaged sectors. Back up now, and replace the disk.', subjects: ['media'] }] },
  }))
  await page.route('**/GetStorage', async (route) => {
    const response = await route.fetch()
    const storage = await response.json()
    storage.disks.push({
      title: 'USB disk', model: 'Example Red', serialNumber: 'EX4711', sizeBytes: '4000787030016', health: 'DISK_HEALTH_FAILING', problem: 'It reports 214 damaged sectors.', damagedSectors: '214',
      healthTime: new Date(Date.now() - 86_400_000).toISOString(), mounts: [{ path: '/srv/media', usedBytes: '1000', totalBytes: '4000' }],
    })
    await route.fulfill({ response, json: storage })
  })
  await signIn(page)
  await expect(line(page, 'Storage')).toContainText('The disk “Media” is about to fail. It reports 214 damaged sectors.')
  await expect(line(page, 'Storage').getByRole('link', { name: 'Move data away from media' })).toBeVisible()
  await menu(page, /^Storage \(something is wrong\)$/).click()
  const disk = page.getByRole('row', { name: /Example Red/ })
  await expect(disk).toContainText('Serial number EX4711')
  await expect(disk).toContainText('Failing, replace it')
  await expect(disk).toContainText('It reports 214 damaged sectors.')
  await expect(disk).toContainText('This is from yesterday')
  await expect(page.getByRole('row', { name: /NVMe disk/ })).not.toContainText('This is from')
})

test('the page of the node says what it lacks', async ({ page }) => {
  await page.route('**/GetHealth', (route) => route.fulfill({ json: { problems: [{ kind: 'HEALTH_PROBLEM_KIND_POWER', title: 'The power supply is too weak', text: 'The node gets too little voltage.' }] } }))
  await signIn(page, '/nodes')
  await expect(page.getByRole('main').getByText('The node gets too little voltage.')).toBeVisible()
})

test('a new device has a sign until somebody accepts it', async ({ page }) => {
  let isNew = true
  await pretend(page, () => ({ people: { people: 2, groups: 2, newDevices: isNew ? [{ id: 'none', browser: 'Firefox on Windows', person: { id: 'user-sam', name: 'Sam Example' } }] : [] } }))
  await signIn(page)
  await expect(line(page, 'People')).toContainText('Sam Example has signed in from a new device, Firefox on Windows.')
  await expect(line(page, 'People').getByRole('button', { name: 'Accept Firefox on Windows' })).toBeVisible()
  await menu(page, /^People \(have a look\)$/).click()
  await expect(page.getByRole('navigation', { name: 'People' }).getByRole('link', { name: /^People.* \(have a look\)$/ })).toBeVisible()
  isNew = false
  await page.goto('/')
  await expect(line(page, 'People')).toContainText('Everyone has a passkey.')
  await expect(menu(page, /^People$/)).toBeVisible()
})

test('a button of a line says itself how it goes on', async ({ page }) => {
  await pretend(page, () => ({ apps: { apps: [{ name: 'recipes', title: 'Recipes', problem: 'It does not answer.' }] } }))
  await signIn(page)
  await expect(line(page, 'Apps')).toContainText('Recipes does not work. It does not answer.')
  await line(page, 'Apps').getByRole('button', { name: 'Restart Recipes' }).click()
  await receipt(page, 'Restarted')
})

test('takes back what has changed', async ({ page }) => {
  await signIn(page, '/apps')
  await choose(page, 'Recipes', 'Stop Recipes')
  await receipt(page, 'Stopped')
  await page.goto('/')
  await expect(line(page, 'Apps')).toContainText('Recipes is stopped by you.')
  const changes = page.getByRole('region', { name: 'What changed' })
  await changes.getByRole('button', { name: 'Undo Stop Recipes' }).first().click()
  await expect(line(page, 'Apps')).not.toContainText('stopped')
  await expect(changes.getByText('undone').first()).toBeVisible()
})
