import { expect, test } from '@playwright/test'
import { panelOf, receipt, signIn, streamOf, tell } from './node'

test('a form says why a run could not save it, and keeps what was entered', async ({ page }) => {
  await signIn(page, '/network/names')
  await page.getByRole('link', { name: 'Change the resolver' }).click()
  const form = panelOf(page).getByRole('form', { name: 'Change the resolver' })
  await form.getByRole('combobox', { name: 'DNS resolver' }).selectOption('Another one')
  await form.getByRole('textbox', { name: 'Address of the resolver' }).fill('192.168.1.99')
  // The node makes nothing of it, and each run fails.
  const run = { id: 'abc', title: 'Change the resolver', change: 'change_settings', status: 'RUN_STATUS_RUNNING', steps: [{ title: 'Ask it', status: 'STEP_STATUS_RUNNING' }] }
  await page.route('**/ApplyPlan', (route) => route.fulfill({ json: { run } }))
  await page.route('**/StreamRun', (route) => route.fulfill(streamOf({ run: { ...run, status: 'RUN_STATUS_FAILED', summary: '192.168.1.99 does not answer.', canRetry: true, steps: [{ title: 'Ask it', status: 'STEP_STATUS_FAILED' }] } })))
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(form.getByText('This did not work')).toBeVisible()
  await expect(form.getByText('192.168.1.99 does not answer.')).toBeVisible()
  await expect(form.getByRole('textbox', { name: 'Address of the resolver' })).toHaveValue('192.168.1.99')

  await form.getByRole('button', { name: 'Show what happened' }).click()
  const heading = panelOf(page).getByRole('heading', { name: 'Change the resolver', level: 2 })
  await expect(panelOf(page).getByText('Failed.')).toBeVisible()
  await expect(heading).toBeVisible()
  await panelOf(page).getByRole('button', { name: 'Close', exact: true }).click()
  await expect(form.getByText('This did not work')).toBeVisible()
  await form.getByRole('button', { name: 'Cancel' }).click()
  await expect(panelOf(page)).toHaveCount(0)
})

test('opens the panel for a quick change that nothing takes back', async ({ page }) => {
  await signIn(page, '/nodes/platform')
  await page.route('**/PlanChange', async (route) => {
    const response = await route.fetch()
    const answer = await response.json()
    await route.fulfill({ response, json: { plan: { ...answer.plan, final: true, warnings: ['Nobody can bring it back.'] } } })
  })
  await page.getByRole('button', { name: 'Restart CoreDNS' }).click()
  await expect(panelOf(page).getByRole('heading', { name: 'Restart CoreDNS', level: 2 })).toBeVisible()
  await expect(panelOf(page).getByText(/^Done/)).toBeVisible({ timeout: 20_000 })
  await expect(page.locator('[data-receipt]')).toHaveCount(0)
})

test('shows the update of an app at its containers, and the restart of one only there', async ({ page }) => {
  const app = { kind: 'SUBJECT_KIND_WORKLOAD', name: 'photos' }
  let run: object = { id: 'abc', title: 'Update Photos', change: 'set_app_version', status: 'RUN_STATUS_RUNNING', subjects: [app] }
  await tell(page, () => [run])
  await signIn(page, '/apps/photos')
  const row = (name: string) => page.getByRole('row').filter({ has: page.getByRole('link', { name, exact: true }) })
  await expect(row('photos-web')).toContainText('Updating')
  await expect(row('photos-db')).toContainText('Updating')
  run = { ...run, id: 'def', title: 'Restart photos-db', change: 'restart', subjects: [app, { kind: 'SUBJECT_KIND_CONTAINER', name: 'photos-db' }] }
  await expect(row('photos-db')).toContainText('Restarting')
  await expect(row('photos-web')).not.toContainText(/Updating|Restarting/)
})

test('has space for a long receipt and its way back on a small screen', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await signIn(page, '/storage/volumes')
  await page.getByRole('button', { name: 'Remove nobody_data' }).click()
  const done = page.locator('[data-receipt]').filter({ visible: true })
  await expect(done).toContainText(/Removed\. Kept until \d+ \w+\./)
  const undo = done.getByRole('button', { name: /^Undo/ })
  await expect(undo).toBeInViewport({ ratio: 1 })
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390)
  await undo.click()
  await receipt(page, 'Undone')
  await expect(page.getByRole('button', { name: 'Remove nobody_data' })).toBeVisible()
})
