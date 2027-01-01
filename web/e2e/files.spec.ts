import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { basename, join } from 'node:path'
import { expect, type Page, test } from '@playwright/test'
import { ended, ok, signIn } from './node'

const films = '/storage/files?folder=/srv&path=library/films'
const file = (page: Page, name: string) => page.getByRole('checkbox', { name: `Choose ${name}`, exact: true })
const path = (page: Page) => page.getByRole('navigation', { name: 'Path' })
const text = (name: string, content: string) => ({ name, mimeType: 'text/plain', buffer: Buffer.from(content) })

async function addFile(page: Page, ...files: { name: string; mimeType: string; buffer: Buffer }[]) {
  const chooser = page.waitForEvent('filechooser')
  await page.getByRole('button', { name: 'Add file' }).click()
  await (await chooser).setFiles(files)
}

test('leads through the files of the disks and the apps', async ({ page }) => {
  await signIn(page)
  await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Storage' }).click()
  await page.getByRole('navigation', { name: 'Storage' }).getByRole('link', { name: 'Files' }).click()
  const places = page.getByRole('navigation', { name: 'Places' })
  await expect(places.getByRole('link', { name: 'System 237 GB' })).toHaveAttribute('aria-current', 'true')
  await page.getByRole('link', { name: 'library' }).click()
  await page.getByRole('link', { name: 'films' }).click()
  await expect(path(page)).toContainText('films')
  const rows = page.getByRole('table', { name: 'Files' }).getByRole('row')
  await expect(rows).toHaveText([/^Name/, /Documentaries/, /Holidays 2026/, /the-long-river\.mkv/, /the-long-river\.srt/, /winter-garden\.mkv/])
  await page.getByRole('combobox', { name: 'Order' }).selectOption('Smallest first')
  await expect(rows).toHaveText([/^Name/, /Documentaries/, /Holidays 2026/, /the-long-river\.srt/, /winter-garden\.mkv/, /the-long-river\.mkv/])
  await page.getByRole('searchbox', { name: 'Find a file' }).fill('RIVER')
  await expect(rows).toHaveText([/^Name/, /the-long-river\.srt/, /the-long-river\.mkv/])

  await places.getByRole('link', { name: 'Recipes' }).click()
  await expect(path(page)).toHaveText('Recipes')
  await expect(page.getByRole('row', { name: /recipes\.db/ })).toBeVisible()
})

test('changes a file of a volume, and takes it back', async ({ page }) => {
  await signIn(page, '/storage/volumes')
  await page.getByRole('link', { name: 'recipes_data' }).click()
  await page.getByRole('link', { name: 'Write text' }).click()
  await page.getByRole('textbox', { name: 'Name' }).fill('settings.json')
  const content = page.getByRole('textbox', { name: 'Content' })
  await content.fill('{"trash_days": 30}')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Save settings.json in recipes_data')
  await ok(page)

  await page.getByRole('button', { name: 'Show settings.json' }).click()
  await ended(page, 'Show settings.json of recipes_data')
  await page.getByRole('link', { name: 'Change' }).click()
  await content.fill((await content.inputValue()).replace('30', '60'))
  await page.getByRole('navigation').first().getByRole('link', { name: 'Secrets' }).click()
  await expect(page.getByRole('heading', { name: 'Secrets', level: 1 })).toBeVisible()
  await page.goBack()
  await expect(content).toHaveValue('{"trash_days": 60}')
  await page.getByRole('button', { name: 'Save' }).click()
  await ended(page, 'Save settings.json in recipes_data')
  await page.getByRole('button', { name: 'Undo' }).click()
  await ended(page, 'Undo: Save settings.json in recipes_data')
})

test('does not save a file over a newer version', async ({ page, context }) => {
  const open = async (page: Page, text: string) => {
    await page.goto('/storage/files?folder=/srv&path=library/films/Holidays 2026')
    await page.getByRole('button', { name: 'Show beach.txt' }).click()
    await ended(page, 'Show beach.txt of System/library/films/Holidays 2026')
    await page.getByRole('link', { name: 'Change' }).click()
    const content = page.getByRole('textbox', { name: 'Content' })
    await content.fill(text)
    return content
  }
  await signIn(page, films)
  const content = await open(page, 'Rain.')
  const other = await context.newPage()
  await open(other, 'Snow.')
  await other.getByRole('button', { name: 'Save' }).click()
  await ended(other, /^Save beach\.txt/)

  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('The file has changed in the meantime. Open it again.')).toBeVisible()
  await expect(content).toHaveValue('Rain.')
  await other.getByRole('button', { name: 'Undo' }).click()
  await ended(other, /^Undo: Save beach\.txt/)
})

test('adds, renames, moves, and removes files', async ({ page }) => {
  await signIn(page, films)
  await page.getByRole('button', { name: 'Add folder' }).click()
  await page.getByRole('textbox', { name: 'Name of the new folder' }).fill('Series')
  await page.getByRole('main').locator('form').getByRole('button', { name: 'Add folder' }).click()
  await ended(page, 'Add the folder Series to System/library/films')
  await ok(page)

  await addFile(page, text('one.txt', 'one'), text('two.txt', 'two'))
  await expect(file(page, 'one.txt')).toBeVisible()
  await expect(file(page, 'two.txt')).toBeVisible()
  await addFile(page, text('one.txt', 'another'))
  await expect(page.getByText('one.txt exists already')).toBeVisible()
  await page.getByRole('button', { name: 'Keep both' }).click()
  await file(page, 'one (2).txt').check()
  await page.getByRole('button', { name: 'Rename' }).click()
  await page.getByRole('textbox', { name: 'New name for one (2).txt' }).fill('three.txt')
  await page.getByRole('button', { name: 'Rename' }).click()
  await ended(page, 'Rename one (2).txt to three.txt')
  await ok(page)

  await file(page, 'one.txt').check()
  await file(page, 'two.txt').check()
  await file(page, 'three.txt').check()
  await expect(page.getByText('3 selected')).toBeVisible()
  await page.getByRole('button', { name: 'Move', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Move', exact: true })).toBeDisabled()
  await page.getByRole('link', { name: 'Series' }).click()
  await page.getByRole('button', { name: 'Move', exact: true }).click()
  await ended(page, /^Move 3 files/)
  await ok(page)
  await expect(page.getByText('From System/library/films.')).toHaveCount(0)
  await expect(file(page, 'three.txt')).toBeVisible()

  await path(page).getByRole('link', { name: 'films' }).click()
  await file(page, 'Series').check()
  await page.getByRole('button', { name: 'Remove' }).click()
  await ended(page, 'Remove Series from System/library/films')
  await ok(page)
  await expect(file(page, 'the-long-river.mkv')).toBeVisible()
  await expect(file(page, 'Series')).toHaveCount(0)
  await page.goto('/history')
  await expect(page.getByText('Add 2 files to System/library/films')).toBeVisible()
})

test('lists under Storage what an upload has replaced, and frees the space at once', async ({ page }) => {
  await signIn(page, films)
  const replace = async (content: string) => {
    await addFile(page, text('letter.txt', content))
    await page.getByRole('button', { name: 'Replace' }).click()
    await expect(page.getByRole('progressbar')).toHaveCount(0)
  }
  await addFile(page, text('letter.txt', 'the first'))
  await expect(file(page, 'letter.txt')).toBeVisible()
  await replace('the second one')
  await page.goto('/nodes/storage')
  const removed = page.getByRole('table', { name: 'Removed, and kept for 7 days' })
  const letter = removed.getByRole('row', { name: /^letter\.txt/ })
  await expect(letter).toContainText('on System')
  // Its name is taken, so it cannot come back now.
  await expect(letter.getByRole('button', { name: 'Undo letter.txt' })).toHaveCount(0)
  await letter.getByRole('button', { name: 'Remove now letter.txt' }).click()
  await ended(page, 'Remove letter.txt for good')
  await ok(page)
  await expect(page).toHaveURL(/\/nodes\/storage/)
  await expect(page.getByRole('table', { name: 'Disks' })).toBeVisible()
  await expect(letter).toHaveCount(0)

  await page.goto(films)
  await file(page, 'letter.txt').check()
  await page.getByRole('button', { name: 'Remove' }).click()
  await ended(page, /^Remove letter\.txt/)
  await page.goto('/nodes/storage')
  await letter.getByRole('button', { name: 'Undo letter.txt' }).click()
  await ended(page, 'Bring back letter.txt')
  await ok(page)
  await expect(letter).toHaveCount(0)
})

test('goes on with a file after a break', async ({ page, context }) => {
  test.setTimeout(90_000)
  const film = { name: 'night-train.mkv', mimeType: 'video/x-matroska', buffer: Buffer.alloc(10 << 20, 'film') }
  await signIn(page, films)
  // The connection goes away after the first piece.
  let pieces = 0
  await page.route('**/WriteUpload', (route) => (pieces++ < 1 ? route.continue() : route.abort()))
  await addFile(page, film)
  await expect(page.getByText('3.0 of 10 MB. There is no connection. It goes on by itself.')).toBeVisible()
  await expect(file(page, film.name)).toHaveCount(0)
  await page.unroute('**/WriteUpload')
  await context.setOffline(true)
  await context.setOffline(false)
  await expect(file(page, film.name)).toBeVisible({ timeout: 20_000 })
  await expect(page.getByRole('progressbar')).toHaveCount(0)

  // Another page goes on with what is there.
  pieces = 0
  await page.route('**/WriteUpload', (route) => (pieces++ < 1 ? route.continue() : route.abort()))
  await addFile(page, { ...film, name: 'day-train.mkv' })
  await expect(page.getByText(/There is no connection/)).toBeVisible()
  const other = await context.newPage()
  await page.close({ runBeforeUnload: false })
  await other.goto(films)
  await expect(other.getByText(/^3\.0 of 10 MB are there\. Choose the same file again to go on\.$/)).toBeVisible()
  await other.getByRole('button', { name: 'Cancel day-train.mkv' }).click()
  await expect(other.getByRole('progressbar')).toHaveCount(0)

  // It also goes on with a file in a folder, if it is the same.
  const folder = await mkdtemp(join(tmpdir(), 'trains-'))
  const trains = basename(folder)
  await writeFile(join(folder, 'slow.mkv'), film.buffer)
  await writeFile(join(folder, 'fast.mkv'), 'another')
  pieces = 0
  const third = await context.newPage()
  await third.goto(films)
  await third.route('**/WriteUpload', (route) => (route.request().postDataBuffer()?.length ?? 0) < 1000 || pieces++ < 1 ? route.continue() : route.abort())
  let chooser = third.waitForEvent('filechooser')
  await third.getByRole('button', { name: 'Choose folder' }).click()
  await (await chooser).setFiles(folder)
  await expect(third.getByText(/There is no connection/)).toBeVisible()
  await third.close({ runBeforeUnload: false })
  const goOn = async (name: string) => {
    chooser = other.waitForEvent('filechooser')
    await other.getByRole('button', { name: `Continue ${trains}/slow.mkv` }).click()
    await (await chooser).setFiles(join(folder, name))
  }
  await goOn('fast.mkv')
  await expect(other.getByText('This is another file. Choose slow.mkv with 10 MB.')).toBeVisible()
  await goOn('slow.mkv')
  await expect(other.getByRole('progressbar')).toHaveCount(0)
  await other.getByRole('link', { name: trains }).click()
  await expect(file(other, 'slow.mkv')).toBeVisible()
  await path(other).getByRole('link', { name: 'films' }).click()
  await rm(folder, { recursive: true })
  await file(other, trains).check()
  await file(other, film.name).check()
  await other.getByRole('button', { name: 'Remove' }).click()
  await ended(other, /^Remove 2 files and folders/)
})

test('takes files that somebody drops on the page', async ({ page }) => {
  await signIn(page, '/storage/files?volume=recipes_data')
  await expect(page.getByText('Drop files or whole folders here.', { exact: false })).toBeVisible()
  const files = await page.evaluateHandle(() => {
    const files = new DataTransfer()
    files.items.add(new File(['dropped'], 'dropped.txt'))
    return files
  })
  await page.getByText('Drop files or whole folders here.', { exact: false }).dispatchEvent('drop', { dataTransfer: files })
  await expect(file(page, 'dropped.txt')).toBeVisible()
  const chooser = page.waitForEvent('filechooser')
  await page.getByRole('button', { name: 'Choose folder' }).click()
  await (await chooser).setFiles('src/ui')
  await expect(page.getByRole('link', { name: 'ui', exact: true })).toBeVisible()
  await page.getByRole('checkbox', { name: 'Choose all' }).check()
  await file(page, 'recipes.db').uncheck()
  await page.getByRole('button', { name: 'Remove' }).click()
  await ended(page, /^Remove/)
})

test('downloads a file, and several as an archive', async ({ page }) => {
  await signIn(page, films)
  await file(page, 'the-long-river.srt').check()
  let download = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Download' }).click()
  expect((await download).suggestedFilename()).toBe('the-long-river.srt')
  expect(await readFile(await (await download).path(), 'utf8')).toContain('It began in the hills.')
  await file(page, 'Holidays 2026').check()
  download = page.waitForEvent('download')
  await page.getByRole('button', { name: 'Download' }).click()
  expect((await download).suggestedFilename()).toBe('films.zip')
  expect((await readFile(await (await download).path())).includes('Holidays 2026/beach.txt')).toBe(true)
})

test('only shows the files of a database that runs', async ({ page }) => {
  await signIn(page, '/storage/files?volume=photos_data')
  await expect(page.getByText('You can only look here, and download')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Stop photos-db' })).toBeEnabled()
  await expect(page.getByRole('button', { name: 'Add file' })).toHaveCount(0)
  await file(page, 'settings.json').check()
  await expect(page.getByRole('button', { name: 'Download' })).toBeEnabled()
  await expect(page.getByRole('button', { name: 'Remove' })).toHaveCount(0)
})

test('says why the files of a disk are not there', async ({ page }) => {
  await page.route('**/ListFilePlaces', async (route) => {
    const response = await route.fetch()
    const places = await response.json()
    places.disks?.unshift({ title: 'Archive', path: { folder: '/srv/archive' }, sizeBytes: '2000000000000', blocked: 'It is not connected.' })
    await route.fulfill({ response, json: places })
  })
  await signIn(page, '/storage/files?folder=/srv/archive&path=films')
  await expect(page.getByText('Archive cannot be used right now')).toBeVisible()
  await expect(page.getByRole('main')).toContainText('It is not connected.')
  await expect(page.getByRole('button', { name: 'Add file' })).toHaveCount(0)
  await page.getByRole('link', { name: 'Show the disks' }).click()
  await expect(page).toHaveURL('/storage')
})

test('shows the places first on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await signIn(page, '/storage/files')
  await expect(page.getByRole('table', { name: 'Files' })).toHaveCount(0)
  await page.getByRole('navigation', { name: 'Places' }).getByRole('link', { name: 'Recipes' }).click()
  await expect(page.getByRole('listitem').or(page.getByRole('row', { name: /recipes\.db/ })).first()).toBeVisible()
  await expect(page.getByRole('navigation', { name: 'Places' })).toBeHidden()
  await path(page).getByRole('link', { name: 'All places' }).click()
  await expect(page.getByRole('navigation', { name: 'Places' })).toBeVisible()
})
