import { expect, type Page, test } from '@playwright/test'
import { agree, ended, ok, signIn } from './node'

const reason = 'did not start: PHOTOS_SECRET_KEY is missing'

/** Gives the app the secret that the page of its failed run asks for, and tries again. */
async function addAndTryAgain(page: Page, owner: string, title: string) {
  await page.getByRole('link', { name: 'Add secret' }).click()
  await expect(page.getByLabel('Belongs to').getByRole('option', { name: owner, exact: true })).toHaveJSProperty('selected', true)
  await expect(page.getByLabel('Name')).toHaveValue('PHOTOS_SECRET_KEY')
  await page.getByLabel('Value', { exact: true }).fill('fake-key')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, /PHOTOS_SECRET_KEY/)
  await ok(page)

  // The app has it now, so nothing but the next try is left.
  await ended(page, title, { status: 'failed, went back' })
  await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible()
  await expect(page.getByRole('link', { name: 'Add secret' })).toHaveCount(0)
  await page.getByRole('button', { name: 'Try again' }).click()
  await ended(page, title)
}

test('says why a new version did not start, and tries it again', async ({ page }) => {
  await signIn(page, '/apps/photos/configuration')
  await page.getByRole('link', { name: 'Edit compose.yaml' }).click()
  const file = page.getByRole('textbox', { name: 'compose.yaml' })
  await file.fill((await file.inputValue()).replace(/photos:[\d.]+/, 'photos:2.6.0'))
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Edit Photos', { status: 'failed, went back' })
  const main = page.getByRole('main')
  await expect(main.getByText(`photos-web ${reason}`, { exact: true })).toHaveCount(1)
  await expect(main.getByText('Go back to 2.4.0')).toBeVisible()
  await expect(main.getByText(/^Photos runs with 2\.4\.0 again\./)).toBeVisible()
  await expect(main.getByText('Give it a value, and try again.')).toBeVisible()
  const lines = page.getByRole('list', { name: 'Last lines of photos-web' })
  await expect(lines).toContainText('database: 3 changes applied')
  await expect(lines).toContainText('the container ended with code 1')
  const download = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Download the last lines of photos-web' }).click()
  expect((await download).suggestedFilename()).toBe('photos-web.log')

  // The file waits behind the run, with what is not saved yet.
  await ok(page)
  await expect(file).toHaveValue(/photos:2\.6\.0/)
  await page.goForward()

  await addAndTryAgain(page, 'Photos', 'Edit Photos')
  await ok(page)
  await expect(page).toHaveURL(/\/apps\/photos\/configuration$/)
  await page.getByRole('link', { name: 'Edit compose.yaml' }).click()
  await expect(file).toHaveValue(/PHOTOS_SECRET_KEY: \$\{PHOTOS_SECRET_KEY\}/)

  // Other tests need the older version.
  await page.goto('/apps/photos/versions')
  await page.getByRole('button', { name: 'Go back to version', exact: false }).first().click()
  await ended(page, /^Go back to version/)
})

test('says why a new app did not start, on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await signIn(page, '/apps')
  await page.getByRole('link', { name: 'Add app' }).click()
  await page.getByRole('radio', { name: /^A Compose file/ }).check()
  await page.getByRole('textbox', { name: 'compose.yaml' }).fill('name: gallery\nservices:\n  web:\n    image: ghcr.io/example/photos:2.6.0\n')
  await page.getByRole('button', { name: 'Continue' }).click()
  await page.getByRole('checkbox', { name: /^People open it in the browser/ }).setChecked(false)
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add Gallery', { status: 'failed, went back' })
  await expect(page.getByText(`gallery-web ${reason}`, { exact: true })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390)

  await addAndTryAgain(page, 'Gallery', 'Add Gallery')
  await page.goto('/apps/gallery/configuration')
  await page.getByRole('checkbox', { name: /^Delete its data/ }).check()
  await page.getByRole('button', { name: 'Remove Gallery' }).click()
  await agree(page, 'Remove Gallery?')
  await ended(page, 'Remove Gallery')
})
