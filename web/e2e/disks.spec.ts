import { expect, test } from '@playwright/test'
import { choose, ended, ok, signIn } from './node'

test('uses a disk with what is on it, for backups too, and removes it', async ({ page }) => {
  await signIn(page, '/storage')
  const films = page.getByRole('row', { name: /Example Films/ })
  await expect(films).toContainText('Not in use')
  await films.getByRole('link', { name: 'Use disk Example Films' }).click()
  const form = page.getByRole('form', { name: 'Use USB disk Example Films, 2.0 TB' })
  await expect(form).toBeInViewport({ ratio: 1 })
  await expect(form.getByRole('button', { name: 'Use disk' })).toBeDisabled()
  await form.getByRole('radio', { name: /^Keep what is on it.*“films” with 340 GB of files, ext4/ }).check()
  await expect(form.getByRole('combobox', { name: 'File system' })).toHaveCount(0)
  await form.getByRole('textbox', { name: 'Name' }).fill('Media')
  await expect(form.getByText('/srv/media')).toBeVisible()
  await form.getByRole('button', { name: 'Use disk' }).click()
  await ended(page, 'Use the USB disk as media')
  await ok(page)
  await expect(form).toHaveCount(0)
  await expect(films).toContainText('Media')
  await expect(films).toContainText('340 GB of 2.0 TB')

  await page.goto('/backups/target')
  await page.getByRole('radio', { name: /^A disk/ }).check()
  await expect(page.getByRole('combobox', { name: 'Disk' })).toContainText('Media, 2.0 TB')

  await page.goto('/storage')
  await choose(page, 'Media', 'Remove Media')
  await ended(page, 'Remove the disk media')
  await ok(page)
  await expect(films.getByRole('link', { name: 'Use disk Example Films' })).toBeVisible()
})

test('erases a disk, and keeps the form until it has a good name', async ({ page }) => {
  await signIn(page, '/storage')
  await page.getByRole('row', { name: /SD card/ }).getByRole('link', { name: 'Use disk SD card, 30 GB' }).click()
  const form = page.getByRole('form', { name: 'Use SD card, 30 GB' })
  // There is nothing to keep, so there is no choice.
  await expect(form.getByRole('radio', { name: /^Erase it/ })).toBeChecked()
  await form.getByRole('textbox', { name: 'Name' }).fill('my archive')
  await form.getByRole('button', { name: 'Use disk' }).click()
  await expect(page.getByRole('alert').filter({ hasText: 'name' })).toBeVisible()
  await form.getByRole('textbox', { name: 'Name' }).fill('archive')
  await form.getByRole('combobox', { name: 'File system' }).selectOption('btrfs')
  await form.getByRole('button', { name: 'Use disk' }).click()
  const panel = await ended(page, 'Erase the SD card, and use it as archive')
  await expect(panel).toContainText('This is the SD card, 30 GB, with the serial number 0x1f2e3d4c.')
  await expect(panel.getByRole('button', { name: /^Undo/ })).toHaveCount(0)
  await ok(page)
  await choose(page, 'Archive', 'Remove Archive')
  await ended(page, 'Remove the disk archive')
})

test('says that a disk is missing', async ({ page }) => {
  await page.route('**/GetOverview', async (route) => {
    const response = await route.fetch()
    const problems = [{ kind: 'HEALTH_PROBLEM_KIND_DISK_MISSING', title: 'The disk media is missing', text: 'Connect it again.', subjects: ['media'] }]
    await route.fulfill({ response, json: { ...(await response.json()), storage: { fileSystems: 1, path: '/', usedBytes: '40', totalBytes: '100', problems } } })
  })
  await page.route('**/GetStorage', async (route) => {
    const response = await route.fetch()
    const storage = await response.json()
    storage.disks.push({ title: 'USB disk', model: 'Example Films', sizeBytes: '2199023255552', displayName: 'Media', name: 'media', uses: ['Photos'], blocked: 'It is not connected.', missing: true })
    await route.fulfill({ response, json: storage })
  })
  await signIn(page)
  const now = page.getByRole('list', { name: 'Now' })
  await expect(now).toContainText('The disk media is missing. Connect it again.')
  await now.getByRole('link', { name: 'Show the disks' }).click()
  await expect(page.getByRole('row', { name: /^(Details of )?Media/ })).toContainText(/It is not connected\..*Photos.*Missing/)

  // Another disk can take its place.
  await page.getByRole('link', { name: 'Use disk SD card, 30 GB' }).click()
  await expect(page.getByText('To replace a missing disk, use its name: media.')).toBeVisible()
  await page.getByRole('textbox', { name: 'Name' }).fill('media')
  await expect(page.getByText('It takes the place of the missing disk media.')).toBeVisible()
})

test('a disk for backups that is full or weak leads to what helps', async ({ page }) => {
  await signIn(page)
  let health = 'DISK_HEALTH_GOOD'
  await page.route('**/GetStorage', async (route) => {
    const response = await route.fetch()
    const storage = await response.json()
    // Before the disks of other tests, because the page begins with the first one that needs a look.
    storage.disks.unshift({ title: 'USB disk', model: 'Example Safe', sizeBytes: '1000000000000', displayName: 'Safe', name: 'safe', uses: ['Backups'], health, mounts: [{ path: '/srv/safe', usedBytes: '920000000000', totalBytes: '1000000000000' }] })
    await route.fulfill({ response, json: storage })
  })
  await page.goto('/storage')
  // A clean-up does not help this disk.
  await expect(page.getByText(/Safe is 92 % full: .*Clean up frees .* on System\./)).toBeVisible()
  const safe = page.getByRole('row', { name: /^(Details of )?Safe/ })
  await expect(safe).toContainText('Nearly full')
  // A cell that is too narrow for all of it must not write over the next one.
  for (const width of [1440, 1280, 1180, 1024]) {
    await page.setViewportSize({ width, height: 800 })
    const [used, next] = [safe.getByRole('cell').nth(0), safe.getByRole('cell').nth(1)]
    await expect(async () => {
      const ends = await used.locator('*').evaluateAll((parts) => Math.max(...parts.map((part) => part.getBoundingClientRect().right)))
      expect(ends, `${width}`).toBeLessThanOrEqual((await next.boundingBox())?.x ?? 0)
    }).toPass({ timeout: 5000 })
    expect((await safe.getByRole('meter').boundingBox())?.width, `${width}`).toBeGreaterThan(40)
  }
  await safe.getByRole('link', { name: 'Show the backups on Safe' }).click()
  await expect(page).toHaveURL(/\/backups$/)
  health = 'DISK_HEALTH_WEAK'
  await page.goto('/storage')
  await expect(safe).toContainText('Weak, replace it soon')
  await expect(safe.getByRole('link', { name: 'Show the backups on Safe' })).toBeVisible()
})

test('fixes a disk that the node cannot mount', async ({ page }) => {
  await signIn(page)
  await page.route('**/GetStorage', async (route) => {
    const response = await route.fetch()
    const storage = await response.json()
    storage.disks.push({ title: 'USB disk', model: 'Example Films', sizeBytes: '2199023255552', displayName: 'Media', name: 'media', uses: ['Photos'], health: 'DISK_HEALTH_GOOD', blocked: 'The node cannot mount it. Its file system may be damaged.', repair: '5a1e0f6c-0000-4000-8000-0000000000bb' })
    await route.fulfill({ response, json: storage })
  })
  await page.goto('/storage')
  const media = page.getByRole('row', { name: /^(Details of )?Media/ })
  await expect(media).toContainText(/may be damaged.*Photos.*Does not work/)
  await expect(media).not.toContainText('Good')
  const request = page.waitForRequest('**/PlanChange')
  await media.getByRole('button', { name: 'Fix Media' }).click()
  expect((await request).postDataJSON()).toMatchObject({ change: { useDisk: { name: 'media', keep: '5a1e0f6c-0000-4000-8000-0000000000bb' } } })
})
