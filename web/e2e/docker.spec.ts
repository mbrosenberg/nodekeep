import { expect, test } from '@playwright/test'
import { ended, signIn } from './node'

test('removes an image that nobody needs', async ({ page }) => {
  await signIn(page, '/storage/images')
  await expect(page.getByRole('row', { name: /example\/tools:0\.3\.0/ })).toContainText('nobody')
  await page.getByRole('button', { name: 'Remove ghcr.io/example/tools:0.3.0' }).click()
  await ended(page, 'Remove ghcr.io/example/tools:0.3.0')
  await page.goto('/storage/images')
  await expect(page.getByRole('table', { name: 'Images' })).toBeVisible()
  await expect(page.getByRole('row', { name: /example\/tools/ })).toHaveCount(0)
})

test('removes a volume that nobody uses', async ({ page }) => {
  await signIn(page, '/storage/volumes')
  await expect(page.getByRole('button', { name: 'Remove photos_data' })).toHaveCount(0)
  await page.getByRole('button', { name: 'Remove nobody_data' }).click()
  await ended(page, 'Remove the volume nobody_data')
  await expect(page.getByText(/^Removed\. Kept until \d+ \w+\.$/)).toBeVisible()
  await page.goto('/storage/volumes')
  await expect(page.getByRole('button', { name: 'Remove photos_data' })).toHaveCount(0)
  await expect(page.getByRole('row', { name: /nobody_data/ })).toHaveCount(0)
  await page.goBack()
  await page.getByRole('button', { name: 'Undo Remove the volume nobody_data' }).click()
  await ended(page, 'Undo: Remove the volume nobody_data')
  await expect(page.getByText(/Kept until/)).toHaveCount(0)
  await page.goto('/storage/volumes')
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
