import { expect, test } from 'vitest'
import { nextMissing, reasonOf } from './run-reason'

const web = { reason: 'photos-web did not start: PHOTOS_SECRET_KEY is missing', hint: '', workload: 'photos', missingVariable: 'PHOTOS_SECRET_KEY' }
const worker = { ...web, reason: 'photos-worker did not start: QUEUE_KEY is missing', missingVariable: 'QUEUE_KEY' }
const db = { ...web, reason: 'photos-db did not start: it ended with code 1', hint: 'Its last lines tell more.', missingVariable: '' }
const owners = [{ path: 'apps/photos' }]

test('says each thing once', () => {
  expect(reasonOf('photos-web did not start: PHOTOS_SECRET_KEY is missing.', [web], web, true)).toEqual({ title: web.reason, text: 'Give it a value, and try again.' })
})

test('says what the title does not', () => {
  expect(reasonOf(`${db.reason}. ${web.reason}. It could not go back: no space left.`, [db, web], web, true).text).toBe(`${db.hint} ${web.reason}. It could not go back: no space left.`)
})

test('keeps the summary of a run without a report', () => {
  expect(reasonOf('The image is not there.', [], undefined, false)).toEqual({ title: 'This did not work', text: 'The image is not there.' })
})

test('only says to try again if that is possible', () => {
  expect(reasonOf('', [web], web, false).text).toBe('Give it a value, use it in the Compose file, and make the change again.')
  expect(reasonOf('', [web], undefined, true).text).toBe('Try again once it has a value.')
})

test('goes on with the next variable that an app does not have', () => {
  const secrets = [{ path: 'apps/photos', name: 'PHOTOS_SECRET_KEY' }]
  expect(nextMissing([db, web, worker], { owners, secrets: [] })).toBe(web)
  expect(nextMissing([db, web, worker], { owners, secrets })).toBe(worker)
  expect(reasonOf('', [web, worker], worker, true).text).toBe('Give QUEUE_KEY a value, and try again.')
  expect(nextMissing([db, web], { owners, secrets })).toBeUndefined()
  // The app is gone, and nobody can give it a value.
  expect(nextMissing([web], { owners: [], secrets: [] })).toBeUndefined()
  expect(nextMissing([web])).toBeUndefined()
})
