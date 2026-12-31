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
  const problem = { kind: 'HEALTH_PROBLEM_KIND_DISK_FULL', title: 'The system disk is nearly full', text: '5 GB of 100 GB are free. Remove what nobody needs.', subjects: ['/'] }
  await page.route('**/GetHealth', (route) => route.fulfill({ json: { problems: used > 90 ? [problem] : [] } }))
  let removable: object[] = []
  await page.route('**/GetStorage', async (route) => {
    const response = await route.fetch()
    await route.fulfill({ response, json: { ...(await response.json()), removable } })
  })
  await signIn(page)
  const bar = page.getByRole('banner')
  const main = page.getByRole('main')
  const note = main.getByText('The system disk is nearly full')
  await expect(note).toBeVisible()
  await expect(main.getByRole('link', { name: 'Show: The system disk is nearly full' })).toBeVisible()
  await expect(main.getByRole('link', { name: /^Hardware/ })).toContainText('1 full disk')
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
  await expect(main.getByRole('link', { name: /^Hardware/ })).toContainText('Good')
})

test('warns of a disk that is about to fail, and helps to save the data', async ({ page }) => {
  const problems = [
    { kind: 'HEALTH_PROBLEM_KIND_DISK_FAILS', title: 'The disk “Media” is about to fail', text: 'It reports 214 damaged sectors. Photos and Recipes keep data on it. Back up now, and replace the disk.' },
    { kind: 'HEALTH_PROBLEM_KIND_POWER', title: 'The power supply is too weak', text: 'The node gets too little voltage.' },
  ]
  await page.route('**/GetHealth', (route) => route.fulfill({ json: { problems } }))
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
  const main = page.getByRole('main')
  await expect(main.getByText('Photos and Recipes keep data on it.')).toBeVisible()
  await expect(main.getByText('The power supply is too weak')).toBeVisible()
  await expect(main.getByRole('link', { name: 'Add a place for backups' }).or(main.getByRole('button', { name: 'Back up everything' }))).toBeVisible()
  const hardware = main.getByRole('link', { name: /^Hardware/ })
  await expect(hardware).toContainText('1 disk fails')
  await expect(hardware).toContainText('And 1 other problem')
  await main.getByRole('link', { name: 'Show: The disk “Media” is about to fail' }).click()
  await expect(page).toHaveURL('/nodes/storage')
  const disk = page.getByRole('row', { name: /Example Red/ })
  await expect(disk).toContainText('Serial number EX4711')
  await expect(disk).toContainText('Failing, replace it')
  await expect(disk).toContainText('It reports 214 damaged sectors.')
  await expect(disk).toContainText('This is from yesterday')
  await expect(page.getByRole('row', { name: /NVMe disk/ })).not.toContainText('This is from')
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
