import { readFile } from 'node:fs/promises'
import { expect, test } from '@playwright/test'
import { choose, ended, ok, receipt, signIn } from './node'

test('sets up backups, makes one, and restores an app from it', async ({ page }) => {
  await signIn(page, '/apps')
  await page.getByRole('navigation').first().getByRole('link', { name: 'Backups' }).click()
  await expect(page.getByText('Nodekeep makes no backups yet.')).toBeVisible()
  await page.getByRole('link', { name: 'Add a place for backups' }).click()
  await page.getByRole('radio', { name: /^A disk/ }).check()
  await expect(page.getByRole('combobox', { name: 'Disk' })).toContainText('USB disk backup')
  await page.getByRole('button', { name: 'Save' }).click()
  const panel = await ended(page, 'Set up backups')
  await expect(panel.getByRole('region', { name: 'Recovery key' })).toContainText('fake-recovery-key')

  await ok(page)
  await expect(page.getByText('There is no backup yet')).toBeVisible()
  await page.getByRole('button', { name: 'Back up everything' }).click()
  await ended(page, 'Back up everything', { timeout: 40_000 })
  await page.goto('/backups')
  await expect(page.getByText('Everything has a backup')).toBeVisible()
  await expect(page.getByRole('row', { name: /Photos/ })).toContainText('today')

  await page.getByRole('link', { name: 'Restore Photos', exact: true }).click()
  await page.getByRole('button', { name: 'Test this backup' }).click()
  await ended(page, /^Test the backup/)
  await ok(page)
  await expect(page.getByRole('radio', { name: /Tested/ })).toBeChecked()
  await page.goto('/backups')
  await expect(page.getByText('Your backups work.')).toBeVisible()
  await page.goto('/backups/photos')

  await page.getByRole('button', { name: /^Restore Photos from today/ }).click()
  await ended(page, /^Restore Photos from .* next to the running app$/)
  await ok(page)
  await expect(page.getByRole('row', { name: /^Photos/ })).toHaveCount(2)

  await page.goto('/apps/photos-restored/settings')
  await page.getByRole('checkbox', { name: /^Also remove its data/ }).check()
  await page.getByRole('button', { name: /^Remove Photos/ }).click()
  await ended(page, /^Remove Photos/)
})

test('downloads a file of a backup, and brings back only that', async ({ page }) => {
  await signIn(page, '/backups/photos')
  await page.getByRole('link', { name: 'Show the files of this backup' }).click()
  await expect(page.getByRole('row', { name: /photos-db\.sql/ })).toContainText('Database as SQL')
  await page.getByRole('link', { name: 'photos_data' }).click()
  await page.getByRole('link', { name: 'albums' }).click()
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Download holiday.txt' }).click()
  const file = await download
  expect(file.suggestedFilename()).toBe('holiday.txt')
  expect(await readFile(await file.path(), 'utf8')).toContain('pictures')

  await choose(page, 'holiday.txt', 'Restore holiday.txt')
  await ended(page, /^Restore photos_data\/albums\/holiday.txt from/)
  await ok(page)
  await expect(page.getByRole('heading', { name: 'albums', level: 1 })).toBeVisible()
})

test('copies the backups to a second place, and swaps both', async ({ page }) => {
  await signIn(page, '/backups')
  const places = page.getByRole('table', { name: 'Places' })
  const first = places.getByRole('row').filter({ hasText: 'First place' })
  const second = places.getByRole('row').filter({ hasText: 'Second place' })
  await page.getByRole('link', { name: 'Add a second place' }).click()
  await page.getByRole('radio', { name: /^A disk/ }).check()
  await page.getByRole('textbox', { name: 'Folder' }).fill('/copies')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Set up a second place for backups')
  await ok(page)
  await expect(second).toContainText('/copies')
  await expect(second).toContainText('today')
  await expect(page.getByText(/to 2 places/)).toBeVisible()
  await expect(page.getByRole('link', { name: 'Add a second place' })).toHaveCount(0)

  const swap = async () => {
    await second.getByRole('button', { name: /^More for/ }).click()
    await page.getByRole('menuitem', { name: 'Swap places for backups' }).click()
  }
  await swap()
  await ended(page, 'Use the backups at /copies on USB disk backup')
  await ok(page)
  await expect(first).toContainText('/copies')
  await expect(second).toContainText('/nodekeep')
  await expect(page.getByRole('row', { name: /Photos/ })).toContainText('today')

  await swap()
  await ended(page, 'Use the backups at /nodekeep on USB disk backup')
  await ok(page)
  await second.getByRole('button', { name: /^More for/ }).click()
  await page.getByRole('menuitem', { name: 'Remove the second place' }).click()
  await ended(page, 'Remove the second place for backups')
  await ok(page)
  await expect(second).toHaveCount(0)
  await expect(page.getByRole('link', { name: 'Add a second place' })).toBeVisible()
})

test('shows the last 30 nights, and the backups of an app in its row', async ({ page }) => {
  await signIn(page, '/backups')
  const nights = page.getByRole('figure', { name: 'The last 30 nights' })
  await expect(nights.getByRole('img', { name: /^\d+ backups, \d+ tested, 1 failed$/ })).toHaveCount(1)
  await expect(nights.getByTitle(/, failed: The disk with the backups is not there/)).toHaveCount(1)
  await expect(nights).toContainText(/\d+ apps and Nodekeep/)
  await page.getByRole('button', { name: 'Backups of Photos', exact: true }).click()
  const backups = page.getByRole('table', { name: 'Backups of Photos' })
  await backups.getByRole('link', { name: /^Restore Photos from today/ }).first().click()
  await expect(page.getByRole('heading', { name: 'Restore Photos', level: 1 })).toBeVisible()
  await page.getByRole('button', { name: 'Cancel' }).click()
  await expect(page).toHaveURL(/\/backups(\?|$)/)
  // The page of the app has the same picture, and says what its backups contain.
  await page.getByRole('row', { name: /Photos/ }).first().getByRole('link', { name: 'Photos', exact: true }).click()
  await expect(page).toHaveURL('/apps/photos/data#backups')
  await expect(nights.getByRole('img', { name: /^\d+ backups, \d+ tested/ })).toHaveCount(1)
  await expect(page.getByRole('switch', { name: 'photos_data in the backups' })).toBeVisible()
})

test('keeps long names of apps apart in the last 30 nights', async ({ page }) => {
  await signIn(page)
  await page.route('**/GetBackups', async (route) => {
    const response = await route.fetch()
    const all = (await response.json()) as { items: { title: string }[] }
    await route.fulfill({ response, json: { ...all, items: all.items.map((item, index) => ({ ...item, title: `Paperless documents of family ${index + 1}` })) } })
  })
  await page.goto('/backups')
  const names = page.getByRole('figure', { name: 'The last 30 nights' }).getByTitle(/^Paperless/)
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 })
    await expect(names.first()).toBeVisible()
    const boxes = await names.evaluateAll((all) => all.map((name) => name.getBoundingClientRect()).map(({ top, bottom }) => ({ top, bottom })))
    expect(boxes.length).toBeGreaterThan(1)
    expect(boxes.every(({ top }, index) => index === 0 || top >= (boxes[index - 1]?.bottom ?? 0))).toBe(true)
  }
})

test('leaves a volume out of the backups of an app', async ({ page }) => {
  await signIn(page, '/apps/photos/data')
  const kept = page.getByRole('switch', { name: 'photos_data in the backups' })
  await kept.click()
  await receipt(page, 'Turned off')
  await page.reload()
  await expect(kept).not.toBeChecked()
})

test('needs no secret for a folder of the node', async ({ page }) => {
  await signIn(page, '/backups/target')
  await page.getByRole('radio', { name: /^A folder of this node/ }).check()
  await expect(page.getByRole('textbox', { name: 'Folder' })).toHaveValue('/var/backups/nodekeep')
  await expect(page.getByLabel(/^Recovery key/)).toHaveCount(0)
  await page.getByRole('checkbox', { name: /^Another Nodekeep/ }).check()
  await expect(page.getByLabel(/^Recovery key/)).toBeVisible()
})

test('shows what a server needs', async ({ page }) => {
  await signIn(page, '/backups/target')
  await page.getByRole('radio', { name: /^A server/ }).check()
  await expect(page.getByText(/^ssh-ed25519 /)).toBeVisible()
  await page.getByRole('textbox', { name: 'Server' }).fill('backup.example.net')
  await expect(page.getByRole('button', { name: 'Save' })).toBeVisible()
})
