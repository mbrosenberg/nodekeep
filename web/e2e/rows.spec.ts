import { expect, type Page, test } from '@playwright/test'
import { choose, ended, ok, panelOf, receipt, signIn, tell, undo } from './node'

test('moves through a table with the keyboard, and opens a row in place', async ({ page }) => {
  await signIn(page, '/secrets')
  const secrets = page.getByRole('table', { name: 'Secrets' })
  const first = secrets.getByRole('button', { name: 'DB_PASSWORD of Photos', exact: true })
  const rows = secrets.locator('tr[data-row] [aria-expanded]')
  await expect(first).toBeVisible()
  const at = (await rows.evaluateAll((buttons) => buttons.map((button) => button.ariaLabel))).indexOf('DB_PASSWORD of Photos')
  const next = rows.nth(at + 1)
  await first.focus()
  await page.keyboard.press('ArrowDown')
  await expect(next).toBeFocused()
  await page.keyboard.press('ArrowUp')
  await expect(first).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/open=apps%2Fphotos%2FDB_PASSWORD/)
  await expect(secrets.getByText('apps/photos/DB_PASSWORD')).toBeVisible()
  // The address leads to the open row.
  await page.reload()
  await expect(secrets.getByText('apps/photos/DB_PASSWORD')).toBeVisible()
  // Only one is open at a time.
  await secrets.getByText('Encrypts the data of Pocket ID').click()
  await expect(secrets.getByText('platform/pocket-id/ENCRYPTION_KEY')).toBeVisible()
  await expect(first).toHaveAttribute('aria-expanded', 'false')
  await expect(secrets.getByText('apps/photos/DB_PASSWORD')).toHaveCount(0)
  // What has the focus goes away with the row, and the row has it then.
  await secrets.getByRole('button', { name: /^Show value of ENCRYPTION_KEY/ }).focus()
  await page.keyboard.press('Escape')
  await expect(page).toHaveURL('/secrets')
  await expect(secrets.getByRole('button', { name: 'ENCRYPTION_KEY of Pocket ID', exact: true })).toBeFocused()
  await expect(secrets.getByText('platform/pocket-id/ENCRYPTION_KEY')).toHaveCount(0)
})

test('sorts a table, and keeps the order in the address', async ({ page }) => {
  await signIn(page, '/secrets?of=platform')
  const names = page.getByRole('table', { name: 'Secrets' }).locator('tr[data-row] [aria-expanded]')
  const sorted = async (turned: boolean) => {
    const all = await names.evaluateAll((buttons) => buttons.map((button) => button.ariaLabel?.split(' ')[0] ?? ''))
    const wanted = all.toSorted((a, b) => a.localeCompare(b))
    expect(all).toEqual(turned ? wanted.toReversed() : wanted)
  }
  const head = page.getByRole('columnheader', { name: 'Secret' })
  await head.getByRole('button').click()
  await expect(head).toHaveAttribute('aria-sort', 'ascending')
  await sorted(false)
  await head.getByRole('button').click()
  await expect(head).toHaveAttribute('aria-sort', 'descending')
  await page.reload()
  await expect(head).toHaveAttribute('aria-sort', 'descending')
  await sorted(true)
})

test('opens and leaves the menu of a row with the keyboard', async ({ page }) => {
  await signIn(page, '/apps')
  const more = page.getByRole('button', { name: 'More for Photos' })
  await more.press('Enter')
  const menu = page.getByRole('menu', { name: 'More for Photos' })
  await expect(menu.getByRole('menuitem').first()).toBeFocused()
  await page.keyboard.press('ArrowUp')
  await expect(menu.getByRole('menuitem').last()).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(menu).toBeHidden()
  await expect(more).toBeFocused()
})

test('says who has stopped an app, and starts it from its row', async ({ page }) => {
  await signIn(page, '/apps')
  const recipes = page.getByRole('row', { name: /^Recipes/ })
  await choose(page, 'Recipes', 'Stop Recipes')
  await receipt(page, 'Stopped')
  await expect(recipes).toContainText('Stopped by you')
  await expect(page.getByText(/^\d+ apps, \d+ runs?\./)).toBeVisible()
  await expect(recipes.getByRole('button', { name: 'Start Recipes' })).toBeVisible({ timeout: 20_000 })
  await recipes.getByRole('button', { name: 'Start Recipes' }).click()
  await receipt(page, 'Started')
  await expect(recipes).toContainText('Runs')
  await expect(page.getByText(/^\d+ apps, all run\./)).toBeVisible()
})

test('leads from an update that went back to its run', async ({ page }) => {
  const endTime = new Date().toISOString()
  await tell(page, () => [{ id: 'abc', title: 'Update Photos', change: 'set_app_version', status: 'RUN_STATUS_FAILED', startTime: endTime, endTime, subjects: [{ kind: 'SUBJECT_KIND_WORKLOAD', name: 'photos' }], differences: [{ before: '2.4.0', after: '2.4.1' }], steps: [{ title: 'Start', status: 'STEP_STATUS_FAILED' }, { title: 'Go back', goesBack: true, status: 'STEP_STATUS_DONE' }] }])
  await signIn(page, '/apps')
  await expect(page.getByRole('row', { name: /^Photos/ }).getByLabel(/^2\.4\.1 went back today .*\. Show the update of Photos$/)).toHaveAttribute('href', /run=abc/)
})

test('changes who is in a group, and shows what they open', async ({ page }) => {
  await signIn(page, '/people/groups')
  const family = page.getByRole('row', { name: /^Family/ })
  await expect(family).toContainText('Alex Example, Sam Example')
  const picture = page.getByRole('region', { name: 'Who opens what' })
  await expect(picture).toContainText(/1 of \d people can change everything/)
  await page.getByRole('link', { name: 'Change Family' }).click()
  await panelOf(page).getByRole('checkbox', { name: /^Alex Example/ }).uncheck()
  await panelOf(page).getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Change the group Family')
  await expect(family).not.toContainText('Alex Example')
  await panelOf(page).getByRole('button', { name: /^Undo/ }).click()
  await ended(page, 'Undo: Change the group Family')
  await ok(page)
  await expect(family).toContainText('Alex Example, Sam Example')
  // Everybody who can change the node is one of those.
  await expect(page.getByRole('row', { name: /^Administrators/ }).getByRole('button')).toHaveCount(0)
})

test('shows the history as lanes, by kind, and by person', async ({ page }) => {
  await signIn(page, '/history')
  await expect(page.getByRole('main').getByText('The last 7 days').first()).toBeVisible()
  const history = page.getByRole('table', { name: 'History' })
  await expect(history.getByRole('button', { name: /^Today/ })).toHaveAttribute('aria-expanded', 'true')
  await page.getByRole('button', { name: 'Sign-ins' }).click()
  await expect(page).toHaveURL(/show=sign-ins/)
  await expect(history.getByRole('row').filter({ hasText: 'Signed in' }).first()).toBeVisible()
  await expect(history.getByRole('button', { name: /^Details:/ })).toHaveCount(0)
  await page.getByRole('combobox', { name: 'Who' }).selectOption('Alex Example')
  await expect(page).toHaveURL(/who=Alex/)
  await expect(history.getByRole('row').filter({ hasText: 'Signed in' }).first()).toContainText('Alex Example')
  await page.getByRole('searchbox', { name: 'Find in the history' }).fill('no such thing')
  await expect(page.getByText('Nothing matches.')).toBeVisible()
})

test('puts the runs of a day that found nothing new into one row', async ({ page }) => {
  const time = new Date().toISOString()
  const look = (id: string) => ({ time, actor: 'Schedule', title: 'Look for new versions', kind: 'HISTORY_KIND_JOB', nothingNew: true, run: { id, title: 'Look for new versions', status: 'RUN_STATUS_SUCCEEDED', startTime: time, endTime: time } })
  await page.route('**/ListHistory*', (route) => route.fulfill({ json: { entries: [look('one'), look('two')] } }))
  await signIn(page, '/history')
  await expect(page.getByText('2 runs found nothing new: Look for new versions 2 times')).toBeVisible()
  await page.getByRole('button', { name: 'Show the runs of Today that found nothing new' }).click()
  await expect(page.getByRole('button', { name: 'Details: Look for new versions' })).toHaveCount(2)
})

test('has the same columns again after a search that finds nothing', async ({ page }) => {
  await signIn(page, '/secrets')
  const heads = page.getByRole('table', { name: 'Secrets' }).getByRole('columnheader')
  const widths = () => heads.evaluateAll((all) => all.map((head) => Math.round(head.getBoundingClientRect().width)))
  await expect(heads.first()).toBeVisible()
  const before = await widths()
  const search = page.getByRole('searchbox', { name: 'Find a secret' })
  await search.fill('no such thing')
  await expect(heads).toHaveCount(0)
  await search.fill('')
  await expect.poll(widths).toEqual(before)
  // It still sees how much space there is.
  await page.setViewportSize({ width: 960, height: 800 })
  await expect(heads).toHaveCount(before.length - 3)
})

test('leads to a row after many others, and to one in a folded group', async ({ page }) => {
  const secretsOf = (path: string, owner: string, count: number) => Array.from({ length: count }, (_, index) => ({ path, owner, name: `KEY_${index}` }))
  await page.route('**/ListSecrets*', (route) => route.fulfill({ json: { secrets: [...secretsOf('apps/photos', 'Photos', 130), ...secretsOf('platform/traefik', 'Traefik', 130)], refusedReads: 0 } }))
  await signIn(page, '/secrets')
  const secrets = page.getByRole('table', { name: 'Secrets' })
  const rows = secrets.locator('tr[data-row]')
  await expect(rows).toHaveCount(100)
  // A group whose rows come later has its title.
  const platform = secrets.getByRole('button', { name: /^Of the platform/ })
  await expect(platform).toHaveAttribute('aria-expanded', 'false')
  await platform.click()
  await expect(platform).toHaveAttribute('aria-expanded', 'true')
  await expect(rows).toHaveCount(200)

  await page.goto('/secrets?open=platform%2Ftraefik%2FKEY_125')
  const last = secrets.getByRole('button', { name: 'KEY_125 of Traefik' })
  await expect(last).toHaveAttribute('aria-expanded', 'true')
  await expect(last).toBeInViewport()
  // Whoever folds its group closes it.
  await platform.click()
  await expect(platform).toHaveAttribute('aria-expanded', 'false')
  await expect(page).toHaveURL('/secrets')
})

test('keeps a name that somebody types while somebody else changes the group', async ({ page, context }) => {
  await signIn(page, '/people/groups')
  await page.getByRole('link', { name: 'Change Family' }).click()
  await panelOf(page).getByRole('textbox', { name: 'Name' }).fill('Our family')
  const member = (page: Page) => panelOf(page).getByRole('checkbox', { name: /^Alex Example/ })
  await expect(member(page)).toBeChecked()

  const other = await context.newPage()
  await other.goto('/people/groups')
  await other.getByRole('link', { name: 'Change Family' }).click()
  await member(other).uncheck()
  await panelOf(other).getByRole('button', { name: 'Save' }).click()
  await ended(other, 'Change the group Family')

  // Otherwise, the name would bring back who has left the group.
  await expect(member(page)).not.toBeChecked()
  await expect(panelOf(page).getByRole('textbox', { name: 'Name' })).toHaveValue('Our family')
  await undo(other)
  await ended(other, 'Undo: Change the group Family')
})

test('says that somebody who is blocked opens nothing', async ({ page }) => {
  await signIn(page, '/people/groups')
  await page.route('**/ListPeople*', async (route) => {
    const response = await route.fetch()
    const { people, ...more } = (await response.json()) as { people: { name: string }[] }
    await route.fulfill({ response, json: { ...more, people: people.map((person) => ({ ...person, blocked: person.name === 'Alex Example' })) } })
  })
  await page.reload()
  const picture = page.getByRole('region', { name: 'Who opens what' })
  await expect(picture).toContainText(/0 of \d people can change everything/)
  await expect(picture).toContainText('Blocked')
})
