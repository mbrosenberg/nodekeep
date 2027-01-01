import { expect, type Page, test } from '@playwright/test'
import { ended, ok, signIn, undo } from './node'

const image = (page: Page, name: string) => page.getByRole('row', { name: new RegExp(`^Details of ${name}`) })

test('says what each image is for', async ({ page }) => {
  await signIn(page, '/storage/images')
  await expect(page.getByRole('img', { name: /^Images: .* After Clean up .*old versions: .*\d not used: / })).toBeVisible()
  await expect(image(page, 'ghcr.io/example/photos:2.4.0')).toContainText(/In use.*now/)
  await expect(image(page, 'ghcr.io/example/photos:2.4.0').getByRole('button', { name: /^Remove/ })).toHaveCount(0)
  await expect(image(page, 'nodekeep-server:1.17.0')).toContainText('One back')
  await expect(image(page, 'nodekeep-server:1.17.0').getByRole('button', { name: /^Remove/ })).toHaveCount(0)
  await expect(image(page, 'ghcr.io/example/tools:0.3.0')).toContainText('Not used')

  await page.getByRole('button', { name: 'Details of ghcr.io/example/photos:2.3.1' }).click()
  await expect(page.getByText('Restore of an older version of Photos would download it again, 1.41 GB.')).toBeVisible()
  await expect(page.getByRole('definition').filter({ hasText: /^sha256:/ })).toBeVisible()

  await page.getByRole('button', { name: /^Built here/ }).first().click()
  await expect(page).toHaveURL(/role=built-here/)
  await expect(image(page, 'recipes-dev:local')).toBeVisible()
  await expect(image(page, 'ghcr.io')).toHaveCount(0)
  await page.getByRole('button', { name: /^All/ }).click()
  await page.getByRole('searchbox', { name: 'Find an image' }).fill('pocket-id')
  await expect(image(page, 'ghcr.io/pocket-id')).toBeVisible()
  await page.getByRole('searchbox', { name: 'Find an image' }).fill('')
  await expect(image(page, 'ghcr.io/pocket-id')).toHaveCount(0)
  await page.getByText(/more have one image each, and it is in use/).getByRole('button', { name: 'Show' }).click()
  await page.getByRole('button', { name: /^Pocket ID/ }).click()
  await expect(image(page, 'ghcr.io/pocket-id')).toBeVisible()
})

test('removes an image that nothing uses', async ({ page }) => {
  await signIn(page, '/storage/images')
  await page.getByRole('button', { name: 'Remove ghcr.io/example/tools:0.3.0' }).click()
  await ended(page, 'Remove ghcr.io/example/tools:0.3.0')
  await page.goto('/storage/images')
  await expect(page.getByRole('table', { name: 'Images' })).toBeVisible()
  await expect(page.getByRole('row', { name: /example\/tools/ })).toHaveCount(0)
})

test('cleans up the images, and keeps one version back', async ({ page }) => {
  await signIn(page, '/storage/images')
  await page.getByRole('button', { name: 'Clean up the images' }).click()
  const panel = await ended(page, 'Clean up the images')
  await expect(panel.getByText(/Freed \d[\d.]* GB\./).first()).toBeVisible()
  await expect(page.getByText('There is nothing to clean up.')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Clean up the images' })).toHaveCount(0)
  await page.getByRole('button', { name: /^Nodekeep/ }).click()
  await expect(image(page, 'nodekeep-server:1.17.0')).toContainText('One back')
  await expect(image(page, 'nodekeep-server:1.16.3')).toHaveCount(0)
  await ok(page)

  await page.getByRole('button', { name: 'More for recipes-dev:local' }).click()
  await page.getByRole('menuitem', { name: 'Remove recipes-dev:local' }).click()
  await ended(page, 'Remove recipes-dev:local')
  await expect(image(page, 'recipes-dev:local')).toHaveCount(0)
})

test('removes a volume that nobody uses', async ({ page }) => {
  await signIn(page, '/storage/volumes')
  await expect(page.getByRole('button', { name: 'Remove photos_data' })).toHaveCount(0)
  await page.getByRole('button', { name: 'Remove nobody_data' }).click()
  const panel = await ended(page, 'Remove the volume nobody_data')
  await expect(panel.getByText(/Kept until \d+ \w+\./)).toBeVisible()
  await expect(page.getByRole('button', { name: 'Remove photos_data' })).toHaveCount(0)
  await expect(page.getByRole('row', { name: /nobody_data/ })).toHaveCount(0)
  await undo(page)
  await ended(page, 'Undo: Remove the volume nobody_data')
  await expect(page.getByText(/Kept until/)).toHaveCount(0)
  await expect(page.getByRole('row', { name: /nobody_data/ })).toBeVisible()
})

test('takes a container over', async ({ page }) => {
  await signIn(page, '/apps')
  await page.getByRole('region', { name: 'Not managed' }).getByRole('link', { name: 'Take over' }).click()
  await expect(page.getByRole('heading', { name: 'Set up Wiki' })).toBeVisible()
  await expect(page.getByRole('textbox', { name: 'compose.yaml' })).toHaveValue(/WIKI_PASSWORD: \$\{WIKI_PASSWORD\}/)
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Take over Wiki')
  await page.goto('/apps')
  await expect(page.getByRole('row', { name: /^Wiki/ })).toBeVisible()
  await expect(page.getByRole('region', { name: 'Not managed' })).toHaveCount(0)
})
