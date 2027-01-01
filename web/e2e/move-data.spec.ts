import { expect, test } from '@playwright/test'
import { choose, ended, ok, signIn } from './node'

test('moves the data of an app to another disk, and back', async ({ page }) => {
  await signIn(page, '/storage')
  await page.getByRole('link', { name: 'Use disk Example Films' }).click()
  await page.getByRole('radio', { name: /^Keep what is on it/ }).check()
  await page.getByRole('textbox', { name: 'Name' }).fill('media')
  await page.getByRole('button', { name: 'Use disk' }).click()
  await ended(page, 'Use the USB disk as media')
  await ok(page)

  await choose(page, 'System', 'Move data from System')
  const photos = page.getByRole('checkbox', { name: /^Photos/ })
  await photos.check()
  await expect(photos).toHaveAccessibleName(/^Photos.* of database/)
  await expect(page.getByRole('radio', { name: /^Media.* free, health is good/ })).toBeChecked()
  await expect(page.getByRole('region', { name: 'Space on Media' })).toContainText(/Now.*After/)
  const steps = page.getByRole('table', { name: 'What happens' })
  await expect(steps.getByRole('row', { name: /Stop Photos, copy the rest/ })).toContainText('Photos does not answer')
  const move = page.getByRole('button', { name: 'Move data' })
  await photos.uncheck()
  await expect(move).toBeDisabled()
  await photos.check()
  await move.click()
  await ended(page, 'Move the data of Photos to Media')
  await ok(page)

  // The disk has the data now, and the other one an old copy.
  const media = page.getByRole('row', { name: /Example Films/ })
  await expect(media).toContainText('Photos')
  await expect(page.getByText('Old copies of moved data')).toBeVisible()
  await media.getByRole('button', { name: 'More for Media' }).click()
  await expect(page.getByRole('menuitem', { name: 'Remove Media' })).toHaveCount(0)
  await page.getByRole('menuitem', { name: 'Move data from Media' }).click()
  await expect(page.getByRole('checkbox', { name: /^Photos/ })).toBeChecked()
  await page.getByRole('button', { name: 'Cancel' }).click()

  // A row leads there with its app.
  await page.getByRole('link', { name: 'Move data of Photos' }).click()
  await expect(page.getByRole('checkbox', { name: /^Photos/ })).toBeChecked()
  await page.getByRole('button', { name: 'Cancel' }).click()

  await page.goto('/history')
  await page.getByRole('button', { name: 'Undo Move the data of Photos to Media' }).first().click()
  await ended(page, 'Undo: Move the data of Photos to Media')
  await page.goto('/storage')
  await choose(page, 'Media', 'Remove Media')
  await ended(page, 'Remove the disk media')
})

test('saves the data of a disk that is about to fail', async ({ page }) => {
  await page.route('**/GetOverview', async (route) => {
    const response = await route.fetch()
    const problems = [{ kind: 'HEALTH_PROBLEM_KIND_DISK_FAILS', title: 'The disk “Media” is about to fail', text: 'It reports 214 damaged sectors. Films and Photos keep data on it. Move the data to another disk, and replace this one.', subjects: ['media'] }]
    await route.fulfill({ response, json: { ...(await response.json()), storage: { fileSystems: 2, path: '/', usedBytes: '40', totalBytes: '100', problems } } })
  })
  let backups = false
  let photosFail = ''
  const gigabytes = (number: number) => String(number * 2 ** 30)
  await page.route('**/GetMoveOptions*', (route) =>
    route.fulfill({
      json: {
        apps: [
          { name: 'films', title: 'Films', parts: [{ disk: 'media', path: '/srv/media/films' }], stays: [{ text: 'The folder /srv/media/music stays, because Radio uses it too.', disk: 'media' }] },
          { name: 'photos', title: 'Photos', parts: [{ disk: 'media', path: '/srv/media/photos' }, { disk: 'media', path: '/srv/media/db', database: true }], noBackup: photosFail },
          { name: 'radio', title: 'Radio', stays: [{ text: 'The folder /srv/media/music stays, because Films uses it too.', disk: 'media' }] },
          { name: 'wiki', title: 'Wiki', parts: [{ path: '/srv/wiki' }] },
        ],
        targets: [
          { displayName: 'System', title: 'NVMe disk', usedBytes: gigabytes(151), totalBytes: gigabytes(238), freeBytes: gigabytes(77), health: 'DISK_HEALTH_GOOD', bytesPerSecond: String(500 * 2 ** 20) },
          { name: 'archive', displayName: 'Archive', title: 'USB disk', totalBytes: gigabytes(1863), freeBytes: gigabytes(1853), health: 'DISK_HEALTH_GOOD', bytesPerSecond: String(100 * 2 ** 20) },
          { name: 'media', displayName: 'Media', title: 'USB disk', usedBytes: gigabytes(848), totalBytes: gigabytes(932), freeBytes: gigabytes(74), health: 'DISK_HEALTH_FAILING', bytesPerSecond: String(100 * 2 ** 20) },
          { name: 'stick', displayName: 'Stick', title: 'USB disk', blocked: 'Its file system exFAT knows neither owners nor rights, and most apps need both.' },
        ],
        backups,
      },
    }),
  )
  await page.route('**/GetMoveSizes*', (route) =>
    route.fulfill({ json: { sizes: { '/srv/media/films': gigabytes(571), '/srv/media/photos': gigabytes(274), '/srv/media/db': gigabytes(3), '/srv/wiki': gigabytes(1) } } }),
  )
  await signIn(page)
  await page.getByRole('link', { name: 'Move data away from media' }).click()
  const what = page.getByRole('region', { name: 'What', exact: true })
  await expect(what.getByRole('checkbox', { name: /^Films 571 GB of files/ })).toBeChecked()
  await expect(what.getByRole('checkbox', { name: /^Photos 274 GB of files, 3.0 GB of database/ })).toBeChecked()
  await expect(what.getByRole('checkbox')).toHaveCount(2)
  await expect(what.getByText('The folder /srv/media/music stays, because Films uses it too.')).toBeVisible()
  await expect(page.getByRole('radio', { name: /^Stick/ })).toBeDisabled()

  const move = page.getByRole('button', { name: 'Move data' })
  await page.getByRole('radio', { name: /^System/ }).check()
  await expect(page.getByText('There is not enough space on System')).toBeVisible()
  await expect(move).toBeDisabled()
  await page.getByRole('radio', { name: /^Archive/ }).check()
  await expect(move).toBeEnabled()
  await expect(page.getByRole('region', { name: 'Space on Media' })).toContainText('After0 B of 932 GB')
  const steps = page.getByRole('table', { name: 'What happens' })
  await expect(steps.getByRole('row')).toHaveCount(5)
  await expect(page.getByText('There is no place for backups')).toBeVisible()
  backups = true
  await page.reload()
  await page.getByRole('radio', { name: /^Archive/ }).check()
  await expect(steps.getByRole('row')).toHaveCount(6)
  await expect(steps.getByRole('row', { name: /Copy while the apps run/ })).toContainText('2 h 30 min')
  await expect(steps.getByRole('row', { name: /Stop both, copy the rest/ })).toContainText('Films and Photos do not answer')
  await expect(steps.getByRole('row', { name: /Back up both/ })).toBeVisible()
  photosFail = 'The place for backups is full.'
  await page.reload()
  await page.getByRole('radio', { name: /^Archive/ }).check()
  await expect(steps.getByRole('row', { name: /Back up Films/ })).toBeVisible()
  await expect(page.getByText('There is no new backup of Photos before')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Back up Photos' })).toBeVisible()
})

test('goes on with the old copy of a disk that is gone', async ({ page }) => {
  const back = [{ app: 'photos', volume: 'photos_data' }]
  await page.route('**/GetStorage*', (route) =>
    route.fulfill({
      json: {
        disks: [{ title: 'USB disk', name: 'media', displayName: 'Media', uses: ['Photos'], missing: true, blocked: 'It is not connected.', hasData: true, waysBack: [{ title: 'Photos', time: '2026-01-04T10:00:00Z', back }] }],
        oldData: [{ key: 'one', title: 'Wiki', path: '/srv/archive/nodekeep-volumes/wiki_data', sizeBytes: String(3 * 2 ** 30), time: '2026-01-02T10:00:00Z', reason: 'Nothing else has what Wiki has stored last there.' }],
      },
    }),
  )
  await signIn(page, '/storage')
  const media = page.getByRole('row', { name: /^(Details of )?Media/ })
  await expect(media).toContainText('Nodekeep has an old copy of Photos from 4 January')
  await expect(media.getByRole('button', { name: 'Remove Media' })).toHaveCount(0)
  const wanted = async (name: string) => {
    const [request] = await Promise.all([page.waitForRequest('**/PlanChange'), page.getByRole('button', { name }).click()])
    return (request.postDataJSON() as { change: unknown }).change
  }
  expect(await wanted('Go back to the old copy of Photos')).toEqual({ moveData: { back } })
  await page.goto('/storage')
  await expect(page.getByRole('row', { name: /^Wiki .srv.archive/ })).toContainText('Nothing else has what Wiki has stored last there.')
  expect(await wanted('Remove the old data of Wiki')).toEqual({ cleanUp: { oldData: 'one' } })
})
