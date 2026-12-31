import { expect, test } from 'vitest'
import { reasonOf } from './run-reason'

const web = { reason: 'photos-web did not start: PHOTOS_SECRET_KEY is missing', hint: 'Give it a value, and try again.' }

test('says each thing once', () => {
  expect(reasonOf('photos-web did not start: PHOTOS_SECRET_KEY is missing.', [web])).toEqual({ title: web.reason, text: web.hint })
})

test('says what the title does not', () => {
  const db = { reason: 'photos-db did not start: it ended with code 1', hint: 'Its last lines may say more.' }
  expect(reasonOf(`${web.reason}. ${db.reason}. It could not go back: no space left.`, [web, db]).text).toBe(`${web.hint} ${db.reason}. It could not go back: no space left.`)
})

test('keeps the summary of a run without a report', () => {
  expect(reasonOf('The image is not there.', [])).toEqual({ title: 'This did not work', text: 'The image is not there.' })
})
