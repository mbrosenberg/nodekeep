import { expect, type Page } from '@playwright/test'

/** Signs in through the identity provider, and ends on the page of the path. */
export async function signIn(page: Page, path = '/', person = 'Alex Example') {
  await page.goto(path)
  await page.getByRole('link', { name: 'Sign in with passkey' }).click()
  await page.getByRole('link', { name: person }).click()
  await expect(page.getByRole('main')).toBeVisible()
}

/** Signs in, and looks for vulnerabilities. */
export async function scan(page: Page) {
  await signIn(page, '/security')
  await page.getByRole('button', { name: 'Scan everything' }).click()
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 20_000 })
}

/** Confirms the plan on the page, and agrees that everything still works if the run asks. */
export async function keep(page: Page, title: string | RegExp) {
  await expect(page.getByRole('heading', { name: title, level: 1 })).toBeVisible()
  await page.getByRole('link', { name: 'Confirm with passkey' }).click()
  await page.getByRole('link', { name: 'Alex Example' }).click()
  await page.getByRole('button', { name: 'Keep' }).click({ timeout: 20_000 })
  await expect(page.getByRole('main').getByText('succeeded', { exact: true })).toBeVisible({ timeout: 20_000 })
}

/** Confirms the plan on the page, and waits until its run has ended. */
export async function confirm(page: Page, title: string | RegExp, status = 'succeeded') {
  await expect(page.getByRole('heading', { name: title, level: 1 })).toBeVisible()
  await page.getByRole('link', { name: 'Confirm with passkey' }).click()
  await expect(page.getByRole('heading', { name: 'Confirm with your passkey' })).toBeVisible()
  await page.getByRole('link', { name: 'Alex Example' }).click()
  await expect(page.getByRole('heading', { name: title, level: 1 })).toBeVisible()
  await expect(page.getByRole('main').getByText(status, { exact: true })).toBeVisible({ timeout: 20_000 })
}
