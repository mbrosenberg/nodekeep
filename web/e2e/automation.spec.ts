import { expect, type Page, test } from '@playwright/test'
import { choose, ended, ok, receipt, signIn } from './node'

const main = (page: Page) => page.getByRole('main')
const section = (page: Page, name: string) => main(page).getByRole('region', { name, exact: true })

/** Chooses a playbook of a public repository. */
async function takeFile(page: Page, repository: string, file: RegExp) {
  await page.getByRole('radio', { name: /^A file from GitHub/ }).check()
  await page.getByRole('textbox', { name: 'Repository' }).fill(repository)
  await page.getByRole('radio', { name: file }).check()
}

test('adds a job from a template in one form, runs it, changes it, and removes it', async ({ page }) => {
  await signIn(page, '/automation')
  await page.getByRole('link', { name: 'Add job', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Save' })).toBeDisabled()
  await page.getByRole('combobox', { name: 'Template' }).selectOption('Restart an app')
  await expect(section(page, 'What it does').getByRole('listitem').first()).toContainText('nodekeep.core.app')
  await page.getByRole('combobox', { name: 'App' }).selectOption('Photos')
  await expect(page.getByRole('textbox', { name: 'Name of the job' })).toHaveValue('Restart Photos')
  await page.getByRole('radio', { name: /^Every few hours/ }).check()
  await page.getByRole('combobox', { name: 'Every' }).selectOption('12')
  await expect(section(page, 'When it runs')).toContainText('Every 12 hours. First')
  const saving = page.waitForRequest('**/PlanChange')
  await page.getByRole('button', { name: 'Save' }).click()
  const { saveJob } = ((await saving).postDataJSON() as { change: { saveJob: { template: string } } }).change
  expect(saveJob.template).toBe('restart-app')
  await receipt(page, 'Saved')

  const row = page.getByRole('row', { name: /^Restart Photos/ })
  await expect(row).toContainText('Every 12 hours')
  await expect(row).toContainText('From the template “Restart an app”')
  await expect(row).toContainText('Never ran')
  // Its playbook was on the page, so the first run checks it by itself.
  await row.getByRole('button', { name: 'Run Restart Photos' }).click()
  await ended(page, 'Restart Photos')
  await ok(page)
  await expect(row).not.toContainText('Never ran')

  await row.getByRole('link', { name: 'Restart Photos', exact: true }).click()
  await expect(section(page, 'With')).toContainText('Photos')
  const results = section(page, 'Results')
  await results.getByRole('button', { name: /^Details: today/ }).click()
  await expect(results.getByRole('link', { name: 'Show in History' })).toBeVisible()
  await page.getByRole('link', { name: 'Change when Restart Photos starts' }).click()
  const form = page.getByRole('form', { name: 'Change Restart Photos' })
  await form.getByRole('radio', { name: /^At a time/ }).check()
  await form.getByRole('combobox', { name: 'On' }).selectOption('Some days')
  // One day always stays.
  await expect(form.getByRole('checkbox', { name: 'Sun' })).toBeDisabled()
  await form.getByRole('checkbox', { name: 'Sat' }).check()
  await form.getByRole('checkbox', { name: 'Sun' }).uncheck()
  await form.getByLabel('At', { exact: true }).fill('05:15')
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(section(page, 'When')).toContainText('Saturdays at 05:15')
  await choose(page, 'Restart Photos', 'Turn off Restart Photos')
  await expect(section(page, 'When')).toContainText('It is off.')
  await choose(page, 'Restart Photos', 'Remove Restart Photos')
  await expect(page).toHaveURL(/\/automation(\?|$)/)
  await expect(row).toHaveCount(0)
  await page.goto('/automation/playbook?name=restart-app')
  await choose(page, 'Restart an app', 'Remove Restart an app')
  await expect(page).toHaveURL(/\/automation\/playbooks/)
})

test('writes a playbook, checks it, and runs it with other values', async ({ page }) => {
  await signIn(page, '/automation/playbook')
  // Nothing is wrong with a form that nobody has filled in.
  await page.getByRole('radio', { name: /^Write it here/ }).check()
  await expect(page.getByText('This cannot run')).toHaveCount(0)
  await page.getByRole('combobox', { name: 'Insert a task' }).selectOption('Back up an app')
  await page.getByRole('combobox', { name: 'Insert a task' }).selectOption('Update an app')
  await expect(section(page, 'What it does').getByRole('listitem').filter({ hasText: 'nodekeep.core' })).toHaveCount(2)
  await expect(page.getByText('There is no app named shop.').first()).toBeVisible()
  const text = page.getByRole('textbox', { name: 'Playbook' })
  await text.fill((await text.inputValue()).replaceAll('shop', 'photos').replace(/name: .*/, 'name: Keep photos new').replace('  tasks:', '  vars:\n    release: newest\n  tasks:'))
  await expect(page.getByRole('textbox', { name: 'Name' })).toHaveValue('keep-photos-new')
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('heading', { level: 1, name: 'Keep photos new' })).toBeVisible()

  await expect(main(page)).toContainText('Not checked yet')
  await expect(page.getByRole('button', { name: 'Run', exact: true })).toHaveCount(0)
  // The first check installs Ansible.
  await page.getByRole('button', { name: 'Check', exact: true }).click()
  await ended(page, 'Check the playbook keep-photos-new')
  await ok(page)
  await expect(main(page)).toContainText('2 tasks would change something')
  await page.getByRole('link', { name: 'Change the values' }).click()
  await page.getByRole('textbox', { name: 'Release' }).fill('2.4.1')
  await page.getByRole('button', { name: 'Close', exact: true }).first().click()
  await expect(section(page, 'Values')).toContainText('2.4.1')
  const running = page.waitForRequest('**/PlanChange')
  await page.getByRole('button', { name: 'Run', exact: true }).click()
  expect(((await running).postDataJSON() as { change: unknown }).change).toEqual({ runPlaybook: { name: 'keep-photos-new', variables: { release: '2.4.1' } } })
  await ended(page, 'Run the playbook keep-photos-new')
  await ok(page)
  await expect(section(page, 'Results').getByRole('row').filter({ hasText: 'Alex Example' })).toHaveCount(2)

  await page.goto('/automation/playbooks')
  await expect(page.getByRole('row', { name: /^Keep photos new/ })).toContainText('No job')
  await choose(page.getByRole('row', { name: /^Keep photos new/ }), 'Keep photos new', 'Remove Keep photos new')
  await expect(page.getByRole('row', { name: /^Keep photos new/ })).toHaveCount(0)
})

test('a job gets another playbook after somebody has seen its tasks, and a template asks for its values first', async ({ page }) => {
  await signIn(page, '/automation/job/change?name=check-the-doorbell&part=with')
  const form = page.getByRole('form', { name: 'Change Check the doorbell' })
  await form.getByRole('combobox', { name: 'Playbook' }).selectOption('Update an app safely')
  await expect(form.getByRole('region', { name: 'What it does' })).toContainText('nodekeep.core.app')
  await form.getByRole('combobox', { name: 'App' }).selectOption('Photos')
  const saving = page.waitForRequest('**/PlanChange')
  await form.getByRole('button', { name: 'Save' }).click()
  // The address of the doorbell belongs to the other playbook.
  expect(((await saving).postDataJSON() as { change: unknown }).change).toMatchObject({ saveJob: { playbookVersion: 1, settings: { playbook: 'update-app', variables: { app: 'photos' } } } })
  await receipt(page, 'Saved')
  await expect(section(page, 'With')).toContainText('Photos')
  await expect(main(page)).not.toContainText('It does not start')

  // Nobody has to check a playbook that the first run of a job checks.
  await page.goto('/automation/playbook?name=update-app')
  await expect(main(page)).toContainText(/The first run of .* checks it\./)
  await page.getByRole('link', { name: 'Check: enter App first' }).click()
  await expect(page.getByRole('combobox', { name: 'App' })).toBeVisible()
})

test('a variable with the name of an app takes another value too', async ({ page }) => {
  await signIn(page, '/automation/add-job')
  await page.getByRole('radio', { name: /^Write it here/ }).check()
  const content = (variable: string) => `- name: Greet\n  hosts: localhost\n  vars:\n    ${variable}: photos\n  tasks:\n    - ansible.builtin.ping:\n`
  await page.getByRole('textbox', { name: 'Playbook' }).fill(content('app'))
  const field = page.getByRole('combobox', { name: 'App', exact: true })
  await field.selectOption('Recipes')
  await field.selectOption('Another value')
  await field.fill('shop-db')
  const saved = async () => {
    const saving = page.waitForRequest('**/PlanChange')
    await page.getByRole('button', { name: 'Save' }).click()
    return ((await saving).postDataJSON() as { change: { saveJob: { settings: { variables?: object } } } }).change.saveJob.settings.variables
  }
  // A value does not outlive the variable that it was for.
  await page.getByRole('textbox', { name: 'Playbook' }).fill(content('shop_app'))
  await page.getByRole('combobox', { name: 'Shop app' }).selectOption('Recipes')
  await page.getByRole('radio', { name: /^Only when I press Run/ }).check()
  expect(await saved()).toEqual({ shop_app: 'recipes' })
  await receipt(page, 'Saved')
  await choose(page.getByRole('row', { name: /^Greet/ }), 'Greet', 'Remove Greet')
  await expect(page.getByRole('row', { name: /^Greet/ })).toHaveCount(0)
})

test('takes a playbook from a list of those in a repository', async ({ page }) => {
  await signIn(page, '/automation/add-playbook')
  await takeFile(page, 'example/notes', /^deploy\/release\.yml/)
  await expect(section(page, 'What it does')).toContainText('Update the notes')
  await page.getByRole('textbox', { name: 'Name' }).fill('release')
  const saving = page.waitForRequest('**/PlanChange')
  await page.getByRole('button', { name: 'Save' }).click()
  // The agent gets the file itself, and limits it to the secrets that it names.
  const { savePlaybook } = ((await saving).postDataJSON() as { change: { savePlaybook: { commit: string; content?: string } } }).change
  expect(savePlaybook.commit).toMatch(/^[0-9a-f]{40}$/)
  expect(savePlaybook.content).toBeUndefined()
  await expect(page.getByRole('heading', { level: 1, name: 'Release the notes' })).toBeVisible()
  await expect(main(page)).toContainText('example/notes')

  // The address names a version, and saving makes a newer one.
  await page.goto('/automation/playbook?name=release&version=1')
  await page.getByRole('button', { name: 'Change the copy' }).click()
  const file = page.getByRole('textbox', { name: 'Playbook' })
  const text = await file.inputValue()
  await file.fill(`${text}\n# mine\n`)
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(section(page, 'Versions').getByRole('listitem')).toHaveCount(2)
  await expect(section(page, 'The file')).toContainText('# mine')
  await page.getByRole('link', { name: 'Show version 1' }).click()
  await expect(main(page)).toContainText('This is version 1.')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(section(page, 'Versions').getByRole('listitem')).toHaveCount(3)
  await expect(section(page, 'The file')).not.toContainText('# mine')
  await choose(page, 'Release the notes', 'Remove Release the notes')
  await expect(page).toHaveURL(/\/automation\/playbooks/)
})

test('shows what is newer on GitHub, and gets it', async ({ page }) => {
  await signIn(page, '/automation/playbook?name=release-recipes')
  await expect(main(page)).toContainText('Newer in the repository.')
  await expect(section(page, 'Results')).toContainText('Failed at step 3 of 5: Wait until Recipes answers: https://recipes.home.example.dev/health does not answer')
  await page.getByRole('button', { name: 'What is newer' }).click()
  const lines = page.getByRole('region', { name: 'Lines of deploy/release.yml' })
  await expect(lines.getByRole('listitem').filter({ hasText: 'Removed:' })).toHaveText(/wait: 60/)
  await expect(lines.getByRole('listitem').filter({ hasText: 'wait: 180' })).toContainText('Added:')
  await page.getByRole('button', { name: 'Update Release Recipes from GitHub' }).click()
  await expect(main(page)).toContainText('Not checked yet')
  await expect(section(page, 'The file')).toContainText('wait: 180')
  await expect(page.getByRole('button', { name: 'What is newer' })).toHaveCount(0)
})

test('shows the jobs on one line of time, and turns one of Nodekeep off and on again', async ({ page }) => {
  await signIn(page, '/automation')
  const row = page.getByRole('row', { name: /^New versions/ })
  await expect(row).toContainText('Every hour')
  await expect(row.getByRole('img', { name: /^Ran 2\d times\. Starts 2\d times\.$/ })).toBeVisible()
  const failed = page.getByRole('row', { name: /^Release Recipes/ })
  await expect(failed).toContainText('Failed at step 3 of 5')
  await expect(failed).toContainText('Recipes runs with 1.9.2 again.')
  await row.getByRole('link', { name: 'New versions', exact: true }).click()
  await choose(page, 'New versions', 'Turn off New versions')
  await expect(section(page, 'When')).toContainText('It is off.')
  await section(page, 'When').getByRole('button', { name: 'Turn on New versions' }).click()
  await expect(section(page, 'When')).toContainText('Every hour.')
})
