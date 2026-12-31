import { expect, type Page, test } from '@playwright/test'
import { agree, ended, ok, signIn } from './node'

const compose = (title: string, version: string) => `name: ${title.toLowerCase()}
services:
  web:
    image: ghcr.io/example/recipes:1.9.2
  db:
    image: postgres:${version} # with the accounts
    environment:
      POSTGRES_USER: budget
      POSTGRES_PASSWORD: \${DB_PASSWORD}
    volumes:
      - db:/var/lib/postgresql/data
volumes:
  db:
`

async function add(page: Page, title: string, version: string) {
  await page.goto('/add-app')
  await page.getByRole('radio', { name: /^A Compose file/ }).check()
  await page.getByRole('textbox', { name: 'compose.yaml' }).fill(compose(title, version))
  await page.getByRole('button', { name: 'Continue' }).click()
  await page.getByRole('checkbox', { name: /^People open it in the browser/ }).uncheck()
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, `Add ${title}`)
}

async function check(page: Page) {
  await page.getByRole('button', { name: 'Check for new versions' }).last().click()
  await ended(page, 'Look for new versions')
  await ok(page)
}

async function remove(page: Page, title: string) {
  await page.goto(`/apps/${title.toLowerCase()}/configuration`)
  await page.getByRole('checkbox', { name: /^Delete its data/ }).check()
  await page.getByRole('button', { name: `Remove ${title}` }).click()
  await agree(page, `Remove ${title}?`)
  await ended(page, `Remove ${title}`)
}

test('moves a database to a newer version, and back', async ({ page }) => {
  await signIn(page, '/apps')
  await add(page, 'Ledger', '14.20')
  await page.goto('/apps/ledger/database?container=ledger-db')
  await expect(page.getByText('Nodekeep has not looked for a newer version yet')).toBeVisible()
  await page.goto('/apps/ledger')
  await expect(page.getByText('Nodekeep has not looked for a newer version yet.')).toBeVisible()
  await check(page)
  await expect(page.getByText('Nodekeep can move the data of ledger-db to PostgreSQL 19.')).toBeVisible()
  await expect(page.getByText('PostgreSQL 14 gets no more security fixes')).toBeVisible()
  // The note has the button, so the list of containers has none.
  await page.getByRole('link', { name: 'Update the database ledger-db' }).click()
  await expect(page.getByRole('heading', { name: 'Update the database', level: 1 })).toBeVisible()
  const main = page.getByRole('main')
  await expect(main).toContainText('Its last version came on 12 November')
  await expect(main).toContainText('postgres:14.20, volume ledger_db')
  await expect(main).toContainText('postgres:19.0, new volume ledger_db_19')
  await expect(page.getByRole('region', { name: 'Not tried yet' })).toBeVisible()

  await page.getByRole('button', { name: 'Test the update of ledger-db' }).click()
  await ended(page, 'Test the update of ledger-db')
  await ok(page)
  const tried = page.getByRole('table', { name: 'Tried with a copy' })
  await expect(tried.getByRole('row', { name: /^Rows/ })).toContainText('same')
  await expect(tried.getByRole('row', { name: /^PostgreSQL 19.0 starts and answers/ })).toContainText('good')
  await expect(page.getByRole('table', { name: 'What happens' }).getByRole('row', { name: /Stop Ledger, write everything out/ })).toContainText(/\d s.*stands still/)

  await page.getByRole('button', { name: 'Update ledger-db to PostgreSQL 19.0' }).click()
  await ended(page, 'Update ledger-db to PostgreSQL 19.0')
  const run = page.url()
  // It leads back to the app.
  await ok(page)
  await expect(page.getByText('The data of PostgreSQL 14.20 is still there')).toBeVisible()
  await expect(page.getByText('PostgreSQL 14 gets no more security fixes')).toHaveCount(0)
  await expect(page.getByRole('row', { name: /ledger-db/ })).toContainText('postgres:19.0')

  await page.goto(run)
  await page.getByRole('button', { name: 'Undo' }).click()
  await expect(page.getByRole('dialog')).toContainText('All that Ledger has saved since then is lost.')
  await agree(page, 'Undo: Update ledger-db to PostgreSQL 19.0?')
  await ended(page, 'Undo: Update ledger-db to PostgreSQL 19.0')
  await page.goto('/apps/ledger')
  await expect(page.getByText('PostgreSQL 14 gets no more security fixes')).toBeVisible()

  await remove(page, 'Ledger')
})

test('leads from the line about a newer version to the update', async ({ page }) => {
  await signIn(page, '/apps')
  await add(page, 'Ledger', '18.2')
  await page.goto('/apps')
  await check(page)
  const database = page.getByRole('row', { name: /ledger-db/ })
  await expect(database).toContainText('PostgreSQL 19 is there. Its data does not fit.')
  await database.getByRole('link', { name: 'Update the database ledger-db' }).click()
  await expect(page.getByText('Another major version cannot read its files, so Nodekeep moves the data.')).toBeVisible()
  await page.getByRole('button', { name: 'Cancel' }).click()
  await expect(page).toHaveURL(/\/apps$/)
  // PostgreSQL 18 has its data at another place than the volume of this app.
  await database.getByRole('link', { name: 'Update the database ledger-db' }).click()
  await expect(page.getByText('Nodekeep cannot move the data')).toBeVisible()
  await page.getByRole('link', { name: 'Change the compose.yaml of Ledger' }).click()
  await expect(page.getByRole('textbox', { name: 'compose.yaml' })).toHaveValue(/postgres:18.2/)
  await page.goto('/apps')
  // Update means the smaller version there, so nothing with the same name leads to the other one.
  const smaller = page.getByRole('row', { name: /photos-db/ })
  await expect(smaller).toContainText('PostgreSQL 19 is there. Its data does not fit.')
  await expect(smaller.getByRole('link', { name: 'Update the database photos-db' })).toHaveCount(0)
  await remove(page, 'Ledger')
})
