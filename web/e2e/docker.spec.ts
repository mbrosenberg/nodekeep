import { expect, test } from '@playwright/test'
import { agree, ended, signIn } from './node'

test('removes an image that nobody needs', async ({ page }) => {
  await signIn(page, '/docker')
  await expect(page.getByRole('row', { name: /example\/tools:0\.3\.0/ })).toContainText('nobody')
  await page.getByRole('button', { name: 'Remove ghcr.io/example/tools:0.3.0' }).click()
  await ended(page, 'Remove ghcr.io/example/tools:0.3.0')
  await page.goto('/docker')
  await expect(page.getByRole('table', { name: 'Images' })).toBeVisible()
  await expect(page.getByRole('row', { name: /example\/tools/ })).toHaveCount(0)
})

test('removes a volume that nobody uses', async ({ page }) => {
  await signIn(page, '/docker/volumes')
  await expect(page.getByRole('button', { name: 'Remove photos_data' })).toHaveCount(0)
  await page.getByRole('button', { name: 'Remove nobody_data' }).click()
  // Whoever presses Enter once too often has not agreed to anything.
  const question = page.getByRole('dialog', { name: 'Remove the volume nobody_data?' })
  await expect(question.getByRole('button', { name: 'Cancel' })).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(question).toBeHidden()
  await page.getByRole('button', { name: 'Remove nobody_data' }).click()
  await agree(page, 'Remove the volume nobody_data?')
  await ended(page, 'Remove the volume nobody_data')
})

test('takes a container over', async ({ page }) => {
  await signIn(page, '/docker/unmanaged')
  await page.getByRole('link', { name: 'Take over' }).click()
  await expect(page.getByRole('heading', { name: 'Set up Wiki' })).toBeVisible()
  await expect(page.getByRole('textbox', { name: 'compose.yaml' })).toHaveValue(/WIKI_PASSWORD: \$\{WIKI_PASSWORD\}/)
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Take over Wiki')
  await page.goto('/docker/unmanaged')
  await expect(page.getByText('Nodekeep manages all containers.')).toBeVisible()
})
