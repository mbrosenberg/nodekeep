import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { MovableAppSchema, MoveTargetSchema } from '../gen/nodekeep/v1/node_pb'
import { about, contentOf, list, moving, sizeOf, timesOf } from './move'

const gigabyte = 2n ** 30n
const films = create(MovableAppSchema, { name: 'films', parts: [{ disk: 'media', path: '/srv/media/films' }] })
const photos = create(MovableAppSchema, {
  name: 'photos',
  parts: [
    { disk: 'media', path: '/srv/media/photos' },
    { disk: '', path: '/srv/photos', database: true },
  ],
})
const sizes = { '/srv/media/films': 600n * gigabyte, '/srv/media/photos': 274n * gigabyte, '/srv/photos': 3n * gigabyte }
const disk = (name: string, megabytes: number) => create(MoveTargetSchema, { name, bytesPerSecond: BigInt(megabytes) * 2n ** 20n })
const [system, media, archive] = [disk('', 500), disk('media', 100), disk('archive', 300)]
const disks = [system, media, archive]

test('says how much of what moves', () => {
  expect(contentOf(moving([films], sizes))).toBe('600 GB of files')
  expect(contentOf(moving([photos], sizes))).toBe('274 GB of files, 3.0 GB of database')
  expect(contentOf(moving([photos], sizes, 'media'))).toBe('3.0 GB of database')
  expect(contentOf([])).toBe('0 B of files')
  expect(sizeOf(moving([films, photos], sizes, 'media'))).toBe(Number(3n * gigabyte))
})

test('does not invent a size', () => {
  const unknown = create(MovableAppSchema, { name: 'wiki', parts: [{ disk: 'media', path: '/srv/media/wiki' }] })
  expect(contentOf(moving([unknown], sizes))).toBeUndefined()
  expect(contentOf(moving([films], undefined))).toBeUndefined()
  expect(timesOf([films, unknown], sizes, disks, archive, [])).toBeUndefined()
})

test('estimates the time from the slower disk', () => {
  const times = timesOf([films], sizes, disks, archive, [])
  expect(about(times?.copy ?? 0)).toBe('1 h 40 min')
  expect(times).toMatchObject({ backup: 60_000, rest: 60_000, compare: 60_000 })
  // The first backup reads all files, and a database is copied twice.
  const first = timesOf([photos], sizes, disks, archive, [photos])
  expect(first?.backup).toBeGreaterThan(40 * 60_000)
  expect(first?.rest).toBeGreaterThan(60_000)
})

test('writes times and names', () => {
  expect(about(4000)).toBe('1 min')
  expect(about(6 * 60_000)).toBe('6 min')
  expect(about(59.6 * 60_000)).toBe('1 h')
  expect(about(188 * 60_000)).toBe('3 h 10 min')
  expect(list(['Films', 'Photos', 'Wiki'])).toBe('Films, Photos and Wiki')
})
