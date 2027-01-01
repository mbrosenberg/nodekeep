import { expect, test } from '@playwright/test'
import { choose, ended, logOf, ok, panelOf, receipt, scan, show, signIn, undo } from './node'

test('adds an app from an image, and removes it', async ({ page }) => {
  await signIn(page, '/apps')
  await page.getByRole('link', { name: 'Add app' }).click()
  await page.getByRole('radio', { name: /^An image/ }).check()
  await page.getByRole('textbox', { name: 'Image' }).fill('ghcr.io/example/links:1.0.0')
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByRole('heading', { name: 'Set up Links' })).toBeVisible()
  await expect(page.getByRole('textbox', { name: 'Address' })).toHaveValue('links.home.example.dev')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add Links')

  await ok(page)
  await expect(page.getByRole('heading', { name: 'Links', level: 1 })).toBeVisible()
  await page.getByRole('navigation', { name: 'Links', exact: true }).getByRole('link', { name: 'Settings' }).click()
  await page.getByRole('checkbox', { name: /^Also remove its data/ }).check()
  await page.getByRole('button', { name: 'Remove Links' }).click()
  await ended(page, 'Remove Links')
  await ok(page)
  await expect(page).toHaveURL(/\/apps$/)
  await expect(page.getByRole('row', { name: /^Photos/ })).toBeVisible()
  await expect(page.getByRole('row', { name: /^Links/ })).toHaveCount(0)
})

test('adds a known app, and asks for nothing', async ({ page }) => {
  await signIn(page, '/add-app')
  await expect(page.getByRole('button', { name: 'Continue' })).toBeDisabled()
  await page.getByRole('searchbox', { name: 'Find an app' }).fill('warranty')
  await expect(page.getByRole('group', { name: 'Known apps' }).getByRole('radio')).toHaveCount(1)
  await page.getByRole('radio', { name: /^Homebox/ }).check()
  await page.getByRole('searchbox', { name: 'Find an app' }).fill('nothing of this')
  await expect(page.getByRole('radio', { name: /^Homebox/ })).toBeChecked()
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByRole('heading', { name: 'Set up Homebox' })).toBeVisible()
  await expect(page.getByText('needs an email address in Nodekeep')).toBeVisible()
  await expect(page.getByRole('region', { name: 'Secrets it asks for' })).toHaveCount(0)
  await expect(page.getByRole('textbox', { name: 'Address' })).toHaveValue('homebox.home.example.dev')
  await expect(page.getByRole('radio', { name: 'Everyone who has an account' })).toBeChecked()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add Homebox')

  await page.goto('/apps/homebox/network')
  await expect(page.getByRole('region', { name: 'Single sign-on' })).toContainText('app-homebox')
  await page.goto('/apps/homebox/settings')
  await page.getByRole('checkbox', { name: /^Also remove its data/ }).check()
  await page.getByRole('button', { name: 'Remove Homebox' }).click()
  await ended(page, 'Remove Homebox')
})

test('does not mix up two known apps', async ({ page }) => {
  await signIn(page, '/add-app')
  let answer = () => {}
  const chosenAgain = new Promise<void>((resolve) => (answer = resolve))
  await page.route('**/DraftApp', async (route) => {
    await chosenAgain
    await route.continue()
  }, { times: 1 })
  await page.getByRole('radio', { name: /^Homebox/ }).check()
  await page.getByRole('button', { name: 'Continue' }).click()
  await page.getByRole('radio', { name: /^Audiobookshelf/ }).check()
  const late = page.waitForResponse('**/DraftApp')
  answer()
  await (await late).finished()
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByRole('heading', { name: 'Set up Audiobookshelf' })).toBeVisible()
})

test('says what is left to do in a known app', async ({ page }) => {
  await signIn(page, '/add-app')
  await page.getByRole('radio', { name: /^Audiobookshelf/ }).check()
  await page.getByRole('button', { name: 'Continue' }).click()
  // Until somebody has set it up, everyone who reaches it could.
  await expect(page.getByRole('checkbox', { name: /^Only the app asks for the sign-in/ })).not.toBeChecked()
  await page.getByRole('button', { name: 'Save' }).click()
  const panel = await ended(page, 'Add Audiobookshelf')
  await expect(panel.getByText('makes the account of the administrator')).toBeVisible()

  await page.goto('/apps/audiobookshelf/network')
  await expect(page.getByRole('region', { name: 'Single sign-on' })).toContainText('turn on OpenID Connect')
  await page.goto('/apps/audiobookshelf/settings')
  await page.getByRole('checkbox', { name: /^Also remove its data/ }).check()
  await page.getByRole('button', { name: 'Remove Audiobookshelf' }).click()
  await ended(page, 'Remove Audiobookshelf')
})

test('keeps all that somebody has entered if a new app does not work', async ({ page }) => {
  await signIn(page, '/apps')
  await page.getByRole('link', { name: 'Add app' }).click()
  await page.getByRole('radio', { name: /^A Compose file/ }).check()
  const file = page.getByRole('textbox', { name: 'compose.yaml' })
  await file.fill('name: board\nservices:\n  web:\n    image: ghcr.io/example/broken:1\n    environment: ["KEY=${KEY}"]\n')
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByRole('heading', { name: 'Set up Board' })).toBeVisible()
  await page.getByRole('textbox', { name: 'Name' }).fill('Our board')
  await page.getByLabel('KEY', { exact: true }).fill('a typed value')
  await page.getByRole('checkbox', { name: /^People open it in the browser/ }).setChecked(true)
  await page.getByRole('textbox', { name: 'Address' }).fill('board.home.example.dev')
  await page.getByRole('textbox', { name: 'Port in the container' }).fill('8080')
  await page.getByRole('radio', { name: 'Everyone who has an account' }).check()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add Our board', { status: 'failed, went back' })

  await ok(page)
  await expect(page.getByRole('heading', { name: 'Set up Board' })).toBeVisible()
  await expect(page.getByRole('textbox', { name: 'Name' })).toHaveValue('Our board')
  await expect(page.getByLabel('KEY', { exact: true })).toHaveValue('a typed value')
  await expect(page.getByRole('textbox', { name: 'Address' })).toHaveValue('board.home.example.dev')
  await expect(page.getByRole('textbox', { name: 'Port in the container' })).toHaveValue('8080')
  await file.fill((await file.inputValue()).replace('broken:1', 'links:1.0.0'))
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add Our board')
  await ok(page)
  await expect(page.getByRole('heading', { name: 'Our board', level: 1 })).toBeVisible()

  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Apps', exact: true }).click()
  await page.getByRole('link', { name: 'Add app' }).click()
  await expect(page.getByRole('heading', { name: 'Add app' })).toBeVisible()
  await page.getByRole('radio', { name: /^A Compose file/ }).check()
  await expect(file).toHaveValue('')

  await page.goto('/apps/board/settings')
  await page.getByRole('checkbox', { name: /^Also remove its data/ }).check()
  await page.getByRole('button', { name: 'Remove Our board' }).click()
  await ended(page, 'Remove Our board')
})

test('gives an address to an app whose file names no port', async ({ page }) => {
  await signIn(page, '/add-app')
  await page.getByRole('radio', { name: /^A Compose file/ }).check()
  await page.getByRole('textbox', { name: 'compose.yaml' }).fill("name: notes\nservices:\n  web:\n    image: 'postgres:18.1'\n")
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByRole('heading', { name: 'Set up Notes' })).toBeVisible()
  await page.getByRole('checkbox', { name: /^People open it in the browser/ }).check()
  await expect(page.getByRole('combobox', { name: 'Container' })).toHaveValue('notes-web')
  await page.getByRole('textbox', { name: 'Address' }).fill('notes.home.example.dev')
  await page.getByRole('textbox', { name: 'Port in the container' }).fill('8080')
  await page.getByRole('checkbox', { name: /^Family/ }).check()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add Notes')
})

test('lets an app sign people in, renews its secret, and turns it off again', async ({ page }) => {
  await signIn(page, '/apps/photos/network')
  const signOn = page.getByRole('region', { name: 'Single sign-on' })
  await signOn.getByRole('textbox', { name: 'Callbacks' }).fill('https://photos.example.org/callback')
  await signOn.getByRole('button', { name: 'Turn on the single sign-on' }).click()
  await expect(page.getByText(/enter only the path/i)).toBeVisible()
  await signOn.getByRole('textbox', { name: 'Callbacks' }).fill('/auth/callback\nphotos.example:///callback')
  await signOn.getByRole('button', { name: 'Turn on the single sign-on' }).click()
  await ended(page, 'Turn on the single sign-on of Photos')

  await page.goto('/apps/photos/network')
  await expect(signOn).toContainText('https://id.home.example.dev')
  await expect(signOn).toContainText('app-photos')
  await expect(signOn.getByRole('button', { name: 'Save the callbacks' })).toHaveCount(0)
  await signOn.getByRole('button', { name: 'Renew the secret of Photos' }).click()
  await ended(page, 'Renew the secret of the single sign-on of Photos')

  // Only Nodekeep changes what Pocket ID has to know.
  await page.goto('/secrets')
  const secret = page.getByRole('row', { name: /^OIDC_CLIENT_SECRET/ })
  await expect(secret).toBeVisible()
  await expect(secret.getByRole('button', { name: /^Remove/ })).toHaveCount(0)

  await page.goto('/apps/photos/network')
  await signOn.getByRole('button', { name: 'Turn off the single sign-on of Photos' }).click()
  await ended(page, 'Turn off the single sign-on of Photos')
  await page.goto('/apps/photos/network')
  await expect(signOn.getByRole('button', { name: 'Turn on the single sign-on' })).toBeVisible()
})

test('adds an app with a single sign-on', async ({ page }) => {
  await signIn(page, '/add-app')
  await page.getByRole('radio', { name: /^A Compose file/ }).check()
  await page.getByRole('textbox', { name: 'compose.yaml' }).fill(
    'name: shop\nservices:\n  web:\n    image: ghcr.io/example/links:1.0.0\n    environment: ["ISSUER=${OIDC_ISSUER}", "CLIENT=${OIDC_CLIENT_ID}", "SECRET=${OIDC_CLIENT_SECRET}"]\n',
  )
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByRole('heading', { name: 'Set up Shop' })).toBeVisible()
  await page.getByRole('checkbox', { name: /^People open it in the browser/ }).setChecked(true)
  await page.getByRole('textbox', { name: 'Address' }).fill('shop.home.example.dev')
  await page.getByRole('textbox', { name: 'Port in the container' }).fill('8080')
  await page.getByRole('radio', { name: 'Everyone who has an account' }).check()
  await expect(page.getByLabel('OIDC_ISSUER')).toBeVisible()
  await page.getByRole('textbox', { name: 'Callbacks' }).fill('/callback')
  await expect(page.getByLabel('OIDC_ISSUER')).toHaveCount(0)
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Add Shop')
  await page.goto('/apps/shop/network')
  await expect(page.getByRole('region', { name: 'Single sign-on' })).toContainText('app-shop')
  await page.goto('/apps/shop/settings')
  await page.getByRole('checkbox', { name: /^Also remove its data/ }).check()
  await page.getByRole('button', { name: 'Remove Shop' }).click()
  await ended(page, 'Remove Shop')
})

test('connects GitHub, and adds an app from a private repository', async ({ page }) => {
  await signIn(page, '/add-app')
  await page.getByRole('radio', { name: /^A repository/ }).check()
  const token = page.getByLabel('Token for private repositories')
  await page.getByRole('textbox', { name: 'Repository' }).fill('example/budget')
  await expect(token).toHaveCount(0)
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByText('If it is private, Nodekeep needs a token for it.')).toBeVisible()
  await token.fill('fake-github-token')
  // Looking at it again, or at something else, does not forget the token.
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByText('If it is private, Nodekeep needs a token for it.')).toBeVisible()
  await page.getByRole('radio', { name: /^A Compose file/ }).check()
  await expect(token).toHaveCount(0)
  await page.getByRole('radio', { name: /^A repository/ }).check()
  await expect(token).toHaveValue('fake-github-token')
  await page.getByRole('button', { name: 'Connect GitHub' }).click()
  await ended(page, 'Save TOKEN of GitHub')

  await ok(page)
  await page.getByRole('radio', { name: /^example\/budget/ }).check()
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByRole('heading', { name: 'Set up Budget' })).toBeVisible()
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await ended(page, 'Add Budget')
  await page.goto('/apps/budget/settings')
  await expect(page.getByRole('region', { name: 'Source' })).toContainText('example/budget')

  // A token can miss a repository.
  await page.goto('/add-app')
  await page.getByRole('radio', { name: /^A repository/ }).check()
  await page.getByRole('textbox', { name: 'Repository' }).fill('example/hidden')
  await page.getByRole('button', { name: 'Continue' }).click()
  await page.getByRole('link', { name: 'Change the token for private repositories' }).click()
  await expect(panelOf(page).getByRole('heading', { name: 'Change TOKEN' })).toBeVisible()
  await page.goto('/secrets?open=platform/github/TOKEN')
  await page.getByRole('button', { name: 'Remove TOKEN of GitHub' }).click()
  await ended(page, 'Remove TOKEN of GitHub')
})

test('shows how busy an app was, and whether its backups work', async ({ page }) => {
  await signIn(page, '/apps/photos')
  const load = page.getByRole('region', { name: 'Load' })
  await load.getByRole('button', { name: '7 days' }).click()
  await expect(page).toHaveURL('/apps/photos?days=7')
  await expect(load.getByRole('img', { name: /^CPU: now .*, highest [1-9].* %$/ })).toBeVisible()
  await expect(load.getByRole('img', { name: /^Memory: now / })).toBeVisible()

  await page.goto('/apps/photos/data')
  const backup = page.getByRole('region', { name: 'Backups' })
  const item = { name: 'photos', title: 'Photos', present: true }
  const at = (daysAgo: number) => new Date(Date.now() - daysAgo * 86_400_000 - 60_000).toISOString()
  let backups: object = { items: [item] }
  await page.route('**/GetBackups', (route) => route.fulfill({ json: backups }))
  await page.reload()
  await expect(backup.getByRole('link', { name: 'Add a place for backups' })).toBeVisible()
  await expect(backup.getByRole('button')).toHaveCount(0)

  const list = [0, 1, 2, 4, 5, 6].map((day) => ({ id: `day ${day}`, createTime: at(day), sizeBytes: '2048', ...(day === 1 && { testTime: at(0) }) }))
  // The night of a backup that is gone stays.
  const attempts = [...list, { createTime: at(8) }].map(({ createTime, ...rest }) => ({ time: createTime, ...('testTime' in rest && { testTime: rest.testTime }) }))
  backups = { target: { title: 'a disk' }, items: [{ ...item, attempts, problem: 'The disk is not there.', problemTime: at(0), missed: 1, backups: list }] }
  await page.reload()
  await expect(backup).toContainText(/The last backup failed .*The disk is not there\./)
  await expect(backup.getByRole('img', { name: '7 backups, 1 tested' })).toBeVisible()
  await expect(backup).toContainText('7 backups, 1 missed')
  await expect(backup.getByRole('button', { name: 'Back up Photos' })).toBeVisible()
  const rows = backup.getByRole('row').filter({ has: page.getByRole('link', { name: /^Restore Photos from/ }) })
  await expect(rows).toHaveCount(4)
  await expect(rows.nth(1)).toContainText('Tested')
  await backup.getByRole('button', { name: 'Show all 6' }).click()
  await expect(rows).toHaveCount(6)
  // While the job is off, nobody waits for a backup.
  backups = { target: { title: 'a disk' }, items: [{ ...item, attempts, backups: list }] }
  await page.reload()
  await expect(backup).toContainText('7 backups')
  await expect(backup).not.toContainText('missed')

  backups = { target: { title: 'a disk' }, items: [{ ...item, overdue: true, attempts: [{ time: at(9), testTime: at(9), testProblem: 'A file is missing.' }], backups: [{ id: 'one', createTime: at(9), testTime: at(9), testProblem: 'A file is missing.' }] }] }
  await page.reload()
  await expect(backup.getByRole('figure')).toContainText(/1 backup.*The restore test failed/)
  await expect(backup).not.toContainText('Not tested yet')
  await expect(backup).toContainText('There is no backup since')
  await expect(backup).toContainText('The restore test failed')
  await rows.getByRole('button', { name: /^The backup from/ }).click()
  await expect(backup).toContainText('Failed: A file is missing.')
  await backup.getByRole('link', { name: /^Restore Photos from/ }).click()
  await expect(page).toHaveURL('/backups/photos?backup=one')
})

test('has all that belongs to an app in seven tabs, where the addresses of before lead too', async ({ page }) => {
  await scan(page)
  await page.goto('/apps/photos')
  const tabs = page.getByRole('navigation', { name: 'Photos' })
  await expect(tabs.getByRole('link')).toHaveText([/^Overview/, /^Security/, /^Network/, /^Data/, /^Settings/, /^Logs/, /^History/])
  const facts = page.getByLabel('About Photos')
  await expect(facts).toContainText('photos.home.example.dev')
  await expect(facts).toContainText('Risk 78, 3 CVEs')
  await expect(facts).toContainText('2.4.1 closes 2 of them')
  await facts.getByRole('link', { name: 'Risk 78, 3 CVEs' }).click()
  await expect(page).toHaveURL('/apps/photos/security')
  await expect(page.getByRole('table', { name: 'Images' }).getByRole('row', { name: /^photos-web/ })).toContainText('release@example.com')
  for (const [before, after] of [
    ['/apps/photos/configuration', '/apps/photos/settings'],
    ['/apps/photos/connections', '/apps/photos/network'],
    ['/apps/photos/versions', '/apps/photos/history'],
    ['/settings/email/photos', '/apps/photos/network#email'],
    ['/security/place?id=ghcr.io%2Fexample%2Fphotos%3A2.4.0', '/apps/photos/security'],
  ] as const) {
    await page.goto(before)
    await expect(page).toHaveURL(after)
    await expect(page.getByRole('heading', { name: 'Photos', level: 1 })).toBeVisible()
  }
})

test('shows only the log of one container of an app', async ({ page }) => {
  await signIn(page, '/apps/photos/logs')
  const log = page.getByRole('list', { name: 'Log' })
  await expect(log).toContainText('photos-db')
  await page.getByRole('combobox', { name: 'Container' }).selectOption('photos-web')
  await expect(page).toHaveURL('/apps/photos/logs?container=photos-web')
  await expect(log).toContainText('GET /albums')
  await expect(log).not.toContainText('photos-db')
})

test('gives an app another repository, and takes that back', async ({ page }) => {
  await signIn(page, '/apps/photos/settings')
  const source = page.getByRole('region', { name: 'Source' })
  await expect(source).toContainText('example/photos')
  await source.getByRole('link', { name: 'Change the source of Photos' }).click()
  await panelOf(page).getByRole('radio', { name: /^None/ }).check()
  await panelOf(page).getByRole('button', { name: 'Save' }).click()
  await receipt(page, 'Saved')
  await expect(source).toContainText('None. Somebody has written its compose.yaml here.')
  await page.locator('[data-receipt]').getByRole('button', { name: /^Undo/ }).click()
  await expect(source).toContainText('example/photos')
})

test('says what is wrong with a Compose file', async ({ page }) => {
  await signIn(page, '/apps/photos/compose')
  const file = page.getByRole('textbox', { name: 'compose.yaml' })
  const before = await file.inputValue()
  await file.fill(before.replace('mem_limit: 512m', 'volumes: [/var/run/docker.sock:/var/run/docker.sock]'))
  await expect(page.getByText('This file cannot be used')).toBeVisible()
  await file.fill(before.replace('photos:2.4.0', `photos:2.4.1@sha256:${'5f'.repeat(32)}`))
  await expect(page.getByText('This file cannot be used')).toHaveCount(0)
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Edit Photos')

  await page.goto('/apps/photos/history')
  await page.getByRole('button', { name: /^What version \d+ changed$/ }).first().click()
  await expect(page.getByLabel('Lines that differ')).toContainText('photos:2.4.1')
  // The long name of the image leaves space for the button.
  const back = page.getByRole('button', { name: 'Restore version 1 of Photos' })
  await back.scrollIntoViewIfNeeded()
  await expect(back).toBeInViewport({ ratio: 1 })
  await back.click()
  await ended(page, 'Restore version 1 of Photos')
})

test('goes back to the file if a change does not work', async ({ page }) => {
  await signIn(page, '/apps/photos/settings')
  await page.getByRole('link', { name: /^Change the compose\.yaml/ }).click()
  const file = page.getByRole('textbox', { name: 'compose.yaml' })
  await file.fill((await file.inputValue()).replace(/photos:[\d.]+/, 'photos-broken:1'))
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Edit Photos', { status: 'failed, went back' })
  await ok(page)
  await expect(file).toHaveValue(/example\/photos-broken:1/)

  // Whoever opens the file again wants the one that is saved.
  await page.getByRole('button', { name: 'Cancel' }).click()
  await page.getByRole('link', { name: /^Change the compose\.yaml/ }).click()
  await expect(file).toHaveValue(/example\/photos:/)
})

test('shows the saved file after a change that works', async ({ page }) => {
  await signIn(page, '/apps/recipes/settings')
  await page.getByRole('link', { name: /^Change the compose\.yaml/ }).click()
  const file = page.getByRole('textbox', { name: 'compose.yaml' })
  const save = page.getByRole('button', { name: 'Save' })
  const before = await file.inputValue()
  await file.fill(`${before}\nx-note: saved\n\n\n`)
  await save.click()
  await ended(page, 'Edit Recipes')
  await ok(page)
  await page.getByRole('link', { name: /^Change the compose\.yaml/ }).click()
  // Nodekeep leaves out the empty lines at the end.
  await expect(file).toHaveValue(/x-note: saved\n$/)
  await expect(save).toBeDisabled()
  await file.fill(before)
  await save.click()
  await ended(page, 'Edit Recipes')
})

test('keeps what is written in a file, and does not overwrite a newer one with it', async ({ page, context }) => {
  await signIn(page, '/apps/recipes/compose')
  const file = page.getByRole('textbox', { name: 'compose.yaml' })
  const before = await file.inputValue()
  await file.fill(`${before}\nx-note: from this tab\n`)
  await page.getByRole('navigation').first().getByRole('link', { name: 'Secrets' }).click()
  await expect(page.getByRole('heading', { name: 'Secrets', level: 1 })).toBeVisible()

  const other = await context.newPage()
  await other.goto('/apps/recipes/compose')
  const sameFile = other.getByRole('textbox', { name: 'compose.yaml' })
  await expect(sameFile).toHaveValue(before)
  await sameFile.fill(`${before}\nx-note: from the other tab\n`)
  await other.getByRole('button', { name: 'Save' }).click()
  await ended(other, 'Edit Recipes')

  await page.goBack()
  await expect(file).toHaveValue(/from this tab/)
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('The app has changed in the meantime.')).toBeVisible()
  await expect(file).toHaveValue(/from this tab/)

  await undo(other)
  await ended(other, 'Undo: Edit Recipes')
})

test('changes the address of an app, and comes back to the app', async ({ page }) => {
  await signIn(page, '/apps/recipes')
  await page.getByRole('navigation', { name: 'Recipes' }).getByRole('link', { name: 'Network' }).click()
  await choose(page, 'recipes.home.example.dev', 'Change recipes.home.example.dev')
  await page.getByRole('checkbox', { name: /^Reachable from the internet/ }).click()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Change recipes.home.example.dev')
  await undo(page)
  await ended(page, 'Undo: Change recipes.home.example.dev')
  await ok(page)
  await expect(page.getByRole('heading', { name: 'Recipes', level: 1 })).toBeVisible()
})

test('edits the newest compose.yaml, also if another tab has changed it', async ({ page, context }) => {
  await signIn(page, '/apps/recipes/settings')
  const edit = page.getByRole('link', { name: /^Change the compose\.yaml/ })
  const file = page.getByRole('textbox', { name: 'compose.yaml' })
  await edit.click()
  await expect(file).toHaveValue(/recipes:1\.9\.2/)
  await page.getByRole('button', { name: 'Cancel' }).click()

  const other = await context.newPage()
  await other.goto('/apps/recipes/compose')
  const sameFile = other.getByRole('textbox', { name: 'compose.yaml' })
  await sameFile.fill(`${await sameFile.inputValue()}\nx-note: from the other tab\n`)
  await other.getByRole('button', { name: 'Save' }).click()
  await ended(other, 'Edit Recipes')

  await edit.click()
  await expect(file).toHaveValue(/from the other tab/)
})

test('changes a setting', async ({ page }) => {
  await signIn(page, '/apps/recipes/settings')
  const values = page.getByRole('table', { name: 'Values' })
  await page.getByRole('link', { name: 'Change the values of Recipes' }).click()
  const save = panelOf(page).getByRole('button', { name: 'Save' })
  await expect(save).toBeDisabled()
  await panelOf(page).getByRole('textbox', { name: 'Memory limit in MB' }).fill('384')
  await save.click()
  await ended(page, 'Configure Recipes')
  await expect(values.getByRole('row', { name: /^Memory limit/ })).toContainText('384 MB')
  // A secret says only which one it is.
  await page.goto('/apps/photos/settings')
  await expect(values.getByRole('row', { name: /^POSTGRES_PASSWORD/ })).toContainText('The secret DB_PASSWORD')
})

test('says what it knows about an app whose compose.yaml is not as it should be', async ({ page }) => {
  await signIn(page, '/apps/photos/settings')
  let change: (app: { composition: { services?: { variableUses?: object[] }[]; error?: string }; volumes: object[] }) => void = ({ composition }) => {
    for (const service of composition.services ?? []) service.variableUses = []
    const [first] = composition.services ?? []
    if (first) first.variableUses = [{ name: 'DATABASE_URL', text: 'postgres://${DB_USER:-photos}:${DB_PASSWORD}@db', variables: ['DB_USER', 'DB_PASSWORD'] }]
  }
  await page.route('**/GetApp', async (route) => {
    const response = await route.fetch()
    const answer = await response.json()
    change(answer.app)
    await route.fulfill({ response, json: answer })
  })
  await page.reload()
  const value = page.getByRole('table', { name: 'Values' }).getByRole('row', { name: /^DATABASE_URL/ })
  await expect(value).toHaveCount(1)
  await expect(value).toContainText('postgres://${DB_USER:-photos}:${DB_PASSWORD}@db')
  await expect(value.getByRole('link')).toHaveText(['DB_PASSWORD'])

  change = (app) => {
    app.volumes = [{ name: 'Unnamed volume of photos-db', unnamed: true, problem: 'It has no name.', uses: [{ container: 'photos-db' }] }]
  }
  await page.goto('/apps/photos/data')
  const volumes = page.getByRole('table', { name: 'Volumes and folders' })
  await expect(volumes).toContainText('In a place that only its image names')
  await expect(volumes.getByRole('link')).toHaveText(['Change'])

  change = (app) => {
    app.composition = { error: 'It has a tab.' }
    app.volumes = []
  }
  await page.reload()
  await expect(page.getByText('Nodekeep cannot read its compose.yaml, so it does not know where the data is.')).toBeVisible()
  await expect(page.getByLabel('About Photos')).toContainText('Unknown')
})

test('shows the logs of a container, and opens a terminal', async ({ page }) => {
  await signIn(page, '/containers/photos-web/logs')
  await expect(page.getByRole('list', { name: 'Log' }).getByRole('listitem').nth(1)).toBeVisible()
  await page.getByRole('link', { name: 'Terminal' }).click()
  await page.getByRole('button', { name: 'Open terminal' }).click()
  await expect(page.getByRole('group', { name: 'Terminal' })).toBeVisible()
  await page.keyboard.type('echo hello from the shell\n')
  await expect(page.locator('.xterm-rows')).toContainText(/hello from the shell[\s\S]*hello from the shell/)
  await page.keyboard.type('exit\n')
  await expect(page.getByRole('button', { name: 'Open terminal' })).toBeVisible()
  await show(page, 'Open a terminal in photos-web')
  await expect(await logOf(page)).toContainText('hello from the shell')
})

test('updates an app from the list of apps', async ({ page }) => {
  await scan(page)
  await page.goto('/apps')
  await expect(page.getByRole('row', { name: /^Photos/ })).toContainText('2.4.1 is there')
  await page.getByRole('button', { name: 'Update Photos' }).click()
  await ended(page, 'Update Photos')
  await page.goto('/apps/photos')
  await expect(page.getByRole('row', { name: /photos-web/ })).toContainText('2.4.1')
  await expect(page.getByRole('row', { name: /photos-web/ })).toContainText(/3\.0\.0 is there.*A new first number/)

  // Other tests need the older version.
  await page.goBack()
  await undo(page)
  await ended(page, 'Undo: Update Photos')
})

test('looks for newer versions of one app, and of all', async ({ page }) => {
  await signIn(page, '/apps/recipes')
  await choose(page, 'Recipes', 'Check Recipes for new versions')
  const panel = await ended(page, 'Look for new versions')
  await expect(panel.getByText('There is nothing newer.')).toBeVisible()
  await page.goto('/apps')
  await page.getByRole('button', { name: 'Check for new versions' }).click()
  await ended(page, 'Look for new versions')
  await page.goto('/apps/photos')
  await expect(page.getByRole('button', { name: 'Update Photos', exact: true })).toBeVisible()
})

test('updates all services at once, and leads to the release notes', async ({ page }) => {
  await scan(page)
  await page.goto('/apps/photos')
  await expect(page.getByRole('row', { name: /photos-web/ }).getByRole('link', { name: 'Release notes' })).toHaveAttribute('href', 'https://github.com/example/photos/releases/tag/v2.4.1')
  await page.goto('/nodes/platform')
  await expect(page.getByRole('row', { name: /Traefik/ })).toContainText('v3.8.4 is there')
  await page.getByRole('button', { name: /^Update all/ }).click()
  await ended(page, /^Update .*Traefik/)
  await page.goto('/nodes/platform')
  await expect(page.getByRole('row', { name: /Traefik/ })).not.toContainText('v3.8.4 is there')

  // Other tests need the older versions.
  await page.goBack()
  await undo(page)
  await ended(page, /^Undo: Update/)
})

test('takes over what is new in the Compose file of a repository', async ({ page }) => {
  await scan(page)
  await page.goto('/apps')
  await page.getByRole('link', { name: 'compose.yaml has changed in its repository' }).click()
  await expect(page.getByRole('region', { name: 'New in example/photos' })).toContainText('+      TITLE: Family photos')
  await expect(page.getByRole('region', { name: 'Not in this file yet' })).toContainText('+      TITLE: Family photos')
  const file = page.getByRole('textbox', { name: 'compose.yaml' })
  await expect(file).toHaveValue(/TITLE: Our photos[^]*cache:/)
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Edit Photos')
  // It leads back by itself.
  await expect(page).toHaveURL(/\/apps\?/)
  await page.goto('/apps/photos')
  await expect(page.getByRole('table', { name: 'Containers' })).toBeVisible()
  await expect(page.getByText('compose.yaml has changed')).toBeHidden()

  // Other tests need the older file.
  await page.goBack()
  await undo(page)
  await ended(page, 'Undo: Edit Photos')
  await page.goto('/apps/photos')
  await expect(page.getByText('compose.yaml has changed in example/photos: ')).toBeVisible()
})

test('shows an app that waits for its repair after an interruption', async ({ page }) => {
  await signIn(page, '/apps')
  const nextTime = new Date(Date.now() + 5 * 60_000).toISOString()
  await page.route('**/ListWorkloads', async (route) => {
    const response = await route.fetch()
    const answer = await response.json()
    const photos = answer.apps.find((app: { name: string }) => app.name === 'photos')
    photos.interruption = { runTitle: 'Restore Photos from today, 08:00', problem: 'The disk “USB disk backup” cannot be used. Is it connected?', nextTime, incomplete: true }
    photos.containers = []
    await route.fulfill({ response, json: answer })
  })
  await page.goto('/apps/photos')
  await expect(page.getByText('Photos stays stopped, because its data may be incomplete')).toBeVisible()
  await expect(page.getByText(/“Restore Photos from today, 08:00” did not finish\. .* Is it connected\? Nodekeep tries again (today|tomorrow) \d\d:\d\d\./)).toBeVisible()
  await expect(page.getByRole('button', { name: 'Start Photos' })).toBeVisible()
  // The agent of this test has nothing to repair.
  await page.getByRole('button', { name: 'Try again to repair Photos' }).click()
  await expect(page.getByText('Nothing has to be repaired.')).toBeVisible()
})
