import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { ListFilePlacesResponseSchema } from '../gen/nodekeep/v1/file_pb'
import type { At } from './file-path'
import { appOf, placeOfApp, stepsOf, usersText } from './file-places'

const places = create(ListFilePlacesResponseSchema, {
  disks: [{ title: 'Archive', path: { folder: '/srv/archive' } }, { title: 'System', path: { folder: '/srv' } }],
  apps: [
    { name: 'films', title: 'Films', places: [{ title: 'Archive/films', path: { folder: '/srv/archive', path: 'films' } }] },
    { name: 'photos', title: 'Photos', places: [{ title: 'Archive/photos', path: { folder: '/srv/archive', path: 'photos' } }, { title: 'photos_data', path: { volume: 'photos_data' } }] },
    { name: 'wiki', title: 'Wiki', places: [{ title: 'wiki_data', path: { volume: 'wiki_data' } }] },
  ],
})

const namesOf = (at: At) => stepsOf(places, at).map(({ title }) => title).join(' > ')

test('names the way to a folder', () => {
  expect(namesOf({ folder: '/srv/archive', path: 'films/2024' })).toBe('Archive > films > 2024')
  expect(namesOf({ volume: 'photos_data', path: 'albums' })).toBe('Photos > photos_data > albums')
  expect(namesOf({ volume: 'wiki_data', path: 'pages' })).toBe('Wiki > pages')
  expect(namesOf({ volume: 'a'.repeat(64) })).toBe('a'.repeat(12))
  expect(stepsOf(places, { folder: '/srv/archive', path: 'films/2024' })[1]?.link.search).toEqual({ folder: '/srv/archive', volume: undefined, path: 'films' })
})

test('finds the place of an app, and the app of a place', () => {
  expect(places.apps.map(placeOfApp)).toEqual([{ folder: '/srv/archive', path: 'films' }, { app: 'photos' }, { volume: 'wiki_data' }])
  expect(appOf(places, { folder: '/srv/archive', path: 'films' })).toBeUndefined()
  expect(appOf(places, { volume: 'photos_data' })?.name).toBe('photos')
})

test('says who uses a folder', () => {
  expect(usersText([])).toBe('')
  expect(usersText([{ title: 'Films', reads: true }])).toBe('Films reads this folder')
  expect(usersText([{ title: 'Films', reads: true }, { title: 'Photos', reads: false }])).toBe('Films and Photos use this folder')
  expect(usersText([{ title: 'Films', reads: false }, { title: 'Photos', reads: false }], 'Photos')).toBe('Films uses this folder')
})
