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

/** Waits until the run of a change has ended. */
export async function ended(page: Page, title: string | RegExp, { status = 'succeeded', timeout = 20_000 } = {}) {
  await expect(page.getByRole('heading', { name: title, level: 1 })).toBeVisible()
  // A step can also have failed, below the header.
  await expect(page.getByRole('main').locator('header').getByText(status, { exact: true })).toBeVisible({ timeout })
}

/** Leaves the page of a run, to where it was started. */
export async function ok(page: Page) {
  await page.getByRole('button', { name: 'OK', exact: true }).click()
}

/** Agrees that everything still works, and waits until the run has ended. */
export async function keep(page: Page, title: string | RegExp, timeout = 20_000) {
  await page.getByRole('button', { name: 'Keep', exact: true }).click({ timeout })
  await ended(page, title, { timeout })
}

/** Agrees to what nothing can take back. */
export async function agree(page: Page, title: string | RegExp) {
  await page.getByRole('dialog', { name: title }).getByRole('button', { name: 'Continue' }).click()
}

/** Opens the search, and writes into it. */
export async function find(page: Page, text: string) {
  await page.getByRole('button', { name: /^(Find or do|Search)$/ }).click()
  await page.getByRole('combobox', { name: 'Find or do' }).fill(text)
}
