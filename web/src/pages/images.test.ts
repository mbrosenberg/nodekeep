import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { ImageGroupSchema, ImageRole, ImageSchema } from '../gen/nodekeep/v1/docker_pb'
import { groupsOf, meaningOf } from './images'

const image = (title: string, role: ImageRole, rest: MessageInitShape<typeof ImageSchema> = {}) => create(ImageSchema, { id: title, title, role, sizeBytes: 1445n << 20n, ...rest })
const made = (day: number) => timestampFromDate(new Date(new Date().getFullYear(), 10, day))

test('what belongs to nothing comes after the apps, and what was built here is the last', () => {
  const images = [
    image('tools:1', ImageRole.UNUSED),
    image('dev:local', ImageRole.BUILT_HERE),
    image('postgres:18', ImageRole.IN_USE, { owner: 'Photos' }),
    image('photos:1', ImageRole.OLD, { owner: 'Photos', createTime: made(1) }),
    image('photos:2', ImageRole.OLD, { owner: 'Photos', createTime: made(2) }),
    image('photos:4', ImageRole.IN_USE, { owner: 'Photos', createTime: made(3) }),
    image('photos:3', ImageRole.ONE_BACK, { owner: 'Photos', createTime: made(4) }),
  ]
  const groups = [create(ImageGroupSchema, { builtHere: true }), create(ImageGroupSchema, {}), create(ImageGroupSchema, { owner: 'Wiki' }), create(ImageGroupSchema, { owner: 'Photos' })]
  expect(groupsOf(groups, images).map(({ title, images }) => [title, images.map(({ title }) => title)])).toEqual([
    ['Photos', ['photos:4', 'photos:3', 'photos:2', 'photos:1', 'postgres:18']],
    ['Belongs to nothing', ['tools:1']],
    ['Built here', ['dev:local']],
  ])
})

test('each image says why it stays, or what its removal means', () => {
  expect(meaningOf(image('a', ImageRole.IN_USE, { containers: ['photos-web'] }))).toBe('It is in use, so it stays.')
  expect(meaningOf(image('a', ImageRole.IN_USE, { keptFor: ['Photos'] }))).toBe('Photos needs it to start, so it stays.')
  expect(meaningOf(image('a', ImageRole.ONE_BACK, { keptFor: ['Photos'] }))).toBe('Undo of Photos needs it, so it stays.')
  expect(meaningOf(image('a', ImageRole.ONE_BACK, { keptFor: ['Photos'], keepUntil: made(7) }))).toBe('Undo can bring back Photos until 7 November, so it stays.')
  expect(meaningOf(image('a', ImageRole.ONE_BACK, { owner: 'Traefik' }))).toBe('Nodekeep goes back to it if an update fails, so it stays.')
  expect(meaningOf(image('a', ImageRole.OLD, { owner: 'Photos' }))).toBe('Restore of an older version of Photos would download it again, 1.41 GB.')
  expect(meaningOf(image('a', ImageRole.OLD, { owner: 'Photos', patched: true }))).toMatch(/^Nodekeep has made it/)
})
