import { expect, type Locator, type Page } from '@playwright/test'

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
  await ended(page, 'Scan everything')
  await ok(page)
}

/** The part of the page that shows a run, a form, or all runs. */
export const panelOf = (page: Page) => page.getByRole('complementary', { name: 'Activity' }).or(page.getByRole('dialog', { name: 'Activity' }))

const ends = { succeeded: /^Done/, failed: /^Failed/, canceled: /^Canceled/, 'failed, went back': /^Failed.*, and went back\./ }

/** Shows a run in the panel. A quick one leaves only a receipt, but the list of all runs has it. */
export async function show(page: Page, title: string | RegExp, timeout = 20_000) {
  const panel = panelOf(page)
  const exact = typeof title === 'string'
  const heading = panel.getByRole('heading', { name: title, exact, level: 2 })
  await expect(async () => {
    // A button says itself how its run goes on. The one in the panel may be from before.
    await expect(page.locator('[data-busy]')).toHaveCount(0, { timeout: 100 })
    // One that takes longer opens the panel by itself.
    if (await heading.waitFor({ timeout: 500 }).then(() => true, () => false)) return
    // The list of all runs may be open from the last try, and then there is no button for it.
    if (!(await panel.getByRole('heading', { name: 'Activity', exact: true, level: 2 }).isVisible())) await page.getByRole('button', { name: /^Activity/ }).last().click({ timeout: 500 })
    await panel.getByRole('button', { name: title, exact }).first().click({ timeout: 500 })
    await expect(heading).toBeVisible({ timeout: 500 })
  }).toPass({ timeout })
  return panel
}

/** Waits until the run of a change has ended, and leaves it open in the panel. */
export async function ended(page: Page, title: string | RegExp, { status = 'succeeded', timeout = 20_000 }: { status?: keyof typeof ends; timeout?: number } = {}) {
  const panel = await show(page, title, timeout)
  await expect(panel.getByText(ends[status])).toBeVisible({ timeout })
  return panel
}

/** Does something that is in the menu of a row. name is that of the entry. */
export async function choose(place: Page | Locator, row: string, name: string) {
  await place.getByRole('button', { name: `More for ${row}`, exact: true }).click()
  await place.getByRole('menuitem', { name, exact: true }).click()
}

/** Waits until a quick run has left its receipt, which says for example "Saved". */
export const receipt = (page: Page, word: string) => expect(page.locator('[data-receipt]').filter({ hasText: `${word}.`, visible: true })).toBeVisible({ timeout: 20_000 })

/** Opens the whole log of the run in the panel. */
export async function logOf(page: Page) {
  const panel = panelOf(page)
  await panel.getByRole('button', { name: 'Show log' }).click()
  return panel.getByRole('list', { name: 'Log' })
}

/** Takes back what the run in the panel has done. */
export const undo = (page: Page) => panelOf(page).getByRole('button', { name: /^Undo/ }).click()

/** Closes the panel. */
export async function ok(page: Page) {
  await panelOf(page).getByRole('button', { name: 'Close', exact: true }).click()
  await expect(panelOf(page)).toHaveCount(0)
}

/** Agrees that everything still works, and waits until the run has ended. */
export async function keep(page: Page, title: string | RegExp, timeout = 20_000) {
  await page.getByRole('button', { name: 'Keep', exact: true }).click({ timeout })
  await ended(page, title, { timeout })
}

/** Opens the search, and writes into it. */
export async function find(page: Page, text: string) {
  await page.getByRole('button', { name: /^(Find or do|Search)$/ }).click()
  await page.getByRole('combobox', { name: 'Find or do' }).fill(text)
}

/** What a stream of the node sends before it ends. */
export function streamOf(...messages: object[]) {
  const envelope = (flags: number, content: object) => {
    const body = Buffer.from(JSON.stringify(content))
    const head = Buffer.alloc(5)
    head.writeUInt8(flags)
    head.writeUInt32BE(body.length, 1)
    return Buffer.concat([head, body])
  }
  return { contentType: 'application/connect+json', body: Buffer.concat([...messages.map((message) => envelope(0, message)), envelope(2, {})]) }
}

/** Lets the node tell each page that connects about these runs, and then about nothing more. */
export const tell = (page: Page, runs: () => object[]) => page.route('**/WatchEvents', (route) => route.fulfill(streamOf({ runs: runs() })))
