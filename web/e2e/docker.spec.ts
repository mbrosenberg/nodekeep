import { expect, test } from '@playwright/test'
import { confirm, signIn } from './node'

test('removes the images that nobody needs', async ({ page }) => {
  await signIn(page, '/docker')
  await expect(page.getByRole('row', { name: /example\/tools:0\.3\.0/ })).toContainText('nobody')
  await page.getByRole('button', { name: 'Clean up images' }).click()
  await confirm(page, 'Remove the images that nobody needs')
  await page.goto('/docker')
  await expect(page.getByRole('table', { name: 'Images' })).toBeVisible()
  await expect(page.getByRole('row', { name: /example\/tools/ })).toHaveCount(0)
  await expect(page.getByRole('button', { name: 'Clean up images' })).toHaveCount(0)
})

test('changes a file of a volume, and takes it back', async ({ page }) => {
  await signIn(page, '/docker/volumes')
  await page.getByRole('link', { name: 'photos_data' }).click()
  await page.getByRole('link', { name: 'albums' }).click()
  await expect(page.getByRole('row', { name: /holiday\.txt/ })).toBeVisible()
  await page.getByRole('link', { name: 'photos_data' }).click()
  await page.getByRole('button', { name: 'Show settings.json' }).click()
  await confirm(page, 'Show settings.json of photos_data')
  await expect(page.getByText('"trash_days": 30')).toBeVisible()
  await page.getByRole('link', { name: 'Change' }).click()
  const content = page.getByRole('textbox', { name: 'Content' })
  await content.fill((await content.inputValue()).replace('30', '60'))
  await page.getByRole('button', { name: 'Save' }).click()
  await confirm(page, 'Save settings.json in photos_data')
  await page.getByRole('button', { name: 'Undo' }).click()
  await confirm(page, 'Undo: Save settings.json in photos_data')
})

test('adds and removes a file', async ({ page }) => {
  await signIn(page, '/docker/volumes/photos_data')
  await page.getByRole('link', { name: 'Add file' }).click()
  await page.getByLabel('File from this computer').setInputFiles({ name: 'cover.png', mimeType: 'image/png', buffer: Buffer.from([0, 1, 2, 255]) })
  await expect(page.getByRole('textbox', { name: 'Path in the volume' })).toHaveValue('cover.png')
  await page.getByRole('button', { name: 'Save' }).click()
  await confirm(page, 'Save cover.png in photos_data')
  await page.goto('/docker/volumes/photos_data')
  await page.getByRole('button', { name: 'Remove cover.png' }).click()
  await confirm(page, 'Remove cover.png from photos_data')
})

test('removes a volume that nobody uses', async ({ page }) => {
  await signIn(page, '/docker/volumes')
  await expect(page.getByRole('button', { name: 'Remove photos_data' })).toHaveCount(0)
  await page.getByRole('button', { name: 'Remove nobody_data' }).click()
  await confirm(page, 'Remove the volume nobody_data')
})

test('takes a container over', async ({ page }) => {
  await signIn(page, '/docker/unmanaged')
  await page.getByRole('link', { name: 'Take over' }).click()
  await expect(page.getByRole('heading', { name: 'Set up Wiki' })).toBeVisible()
  await expect(page.getByRole('textbox', { name: 'compose.yaml' })).toHaveValue(/WIKI_PASSWORD: \$\{WIKI_PASSWORD\}/)
  await page.getByRole('button', { name: 'Save' }).click()
  await confirm(page, 'Take over Wiki')
  await page.goto('/docker/unmanaged')
  await expect(page.getByText('Nodekeep manages all containers.')).toBeVisible()
})
