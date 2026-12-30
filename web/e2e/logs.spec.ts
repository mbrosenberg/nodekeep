import { readFile } from 'node:fs/promises'
import { expect, test } from '@playwright/test'
import { signIn } from './node'

test('finds a line that is older than what the page shows', async ({ page }) => {
  await signIn(page, '/containers/pocket-id/logs')
  const log = page.getByRole('region', { name: 'Log' })
  await expect(log.getByRole('status')).toHaveText('500 lines. There are older ones')
  await expect(log).not.toContainText('mail server')

  await log.getByRole('searchbox', { name: 'Find in the log' }).fill('Mail server')
  await expect(log.getByRole('status')).toHaveText('1 line')
  await expect(log).toContainText('ERROR the mail server does not answer')
  await expect(log).toContainText('waiting for more output')
  await expect(page).toHaveURL(/text=Mail/)

  const download = page.waitForEvent('download')
  await log.getByRole('button', { name: 'Download' }).click()
  const lines = (await readFile(await (await download).path(), 'utf8')).trim().split('\n')
  expect(lines).toHaveLength(1)
  expect(lines[0]).toMatch(/^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d.*ERROR the mail server does not answer$/)

  await log.getByRole('combobox', { name: 'Time' }).selectOption({ label: 'Last 24 hours' })
  await expect(log.getByRole('status')).toHaveText('0 lines')
})

test('shows only the problems of a log', async ({ page }) => {
  await signIn(page, '/containers/pocket-id/logs')
  const log = page.getByRole('region', { name: 'Log' })
  await log.getByRole('button', { name: 'Only problems' }).click()
  await expect(log.getByRole('status')).toHaveText('1 line')
  await page.reload()
  await expect(log.getByRole('button', { name: 'Only problems' })).toHaveAttribute('aria-pressed', 'true')
  await expect(log).toContainText('ERROR the mail server does not answer')
})
