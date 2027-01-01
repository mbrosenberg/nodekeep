import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { PatchKind, ScanTargetSchema, VersionState } from '../gen/nodekeep/v1/security_pb'
import { newestVersionOf } from './versions'

const today = new Date()
today.setHours(3, 12, 0, 0)
const checkTime = timestampFromDate(today)
const longAgo = timestampFromDate(new Date(2020, 11, 28, 9))
const image = 'ghcr.io/example/photos:2.4.0'
const update = { kind: PatchKind.VERSION, from: '2.4.0', to: '2.5.0' }
const rebuild = { kind: PatchKind.REBUILD, from: 'nightly', to: 'nightly' }

test.each<[string, MessageInitShape<typeof ScanTargetSchema>, ReturnType<typeof newestVersionOf>]>([
  ['is silent about what nobody checks', { image }, undefined],
  ['shows a newer version', { image, update, versionCheck: { state: VersionState.COMPARED, checkTime } }, { title: '2.5.0 is there', text: 'Checked today 03:12', mark: 'better' }],
  ['says that there is none', { image, versionCheck: { state: VersionState.COMPARED, checkTime } }, { title: 'You have the newest', text: 'Checked today 03:12', mark: 'good' }],
  [
    'tells a database that does not fit from one that is not there',
    { image: 'postgres:17.6-alpine', versionCheck: { state: VersionState.COMPARED, checkTime, databaseOffers: [{ app: 'wiki', text: 'PostgreSQL 19 is there. Its data does not fit.' }, { app: 'photos', text: 'PostgreSQL 18 is there. Its data does not fit.' }] } },
    { title: 'You have the newest 17', text: 'PostgreSQL 18 is there. Its data does not fit. Checked today 03:12.', mark: 'good', remedy: 'database' },
  ],
  [
    'offers no version that only another app supports',
    { image: 'postgres:17.6-alpine', versionCheck: { state: VersionState.COMPARED, checkTime, databaseOffers: [{ app: 'wiki', text: 'PostgreSQL 19 is there. Its data does not fit.' }] } },
    { title: 'You have the newest', text: 'Checked today 03:12', mark: 'good' },
  ],
  [
    'has one way at a time, first to the small update',
    { image: 'postgres:17.6-alpine', update: { ...update, from: '17.6-alpine', to: '17.7-alpine' }, versionCheck: { state: VersionState.COMPARED, checkTime, databaseOffers: [{ app: 'photos', text: 'PostgreSQL 18 is there. Its data does not fit.' }] } },
    { title: '17.7-alpine is there', text: 'Checked today 03:12. PostgreSQL 18 is there. Its data does not fit.', mark: 'better' },
  ],
  [
    'leads to no update of a database that only its own container can make',
    { image: 'mariadb:11.8', versionCheck: { state: VersionState.COMPARED, checkTime, otherData: 'MariaDB 12 is there.' } },
    { title: 'You have the newest 11', text: 'MariaDB 12 is there. Checked today 03:12.', mark: 'good' },
  ],
  [
    'says since when nobody knows it, and why',
    { image, versionCheck: { state: VersionState.UNCHECKED, checkTime: longAgo, failTime: checkTime, reason: 'GitHub refuses the token for images.', token: true } },
    { title: 'Not checked since 28 December 2020', text: 'GitHub refuses the token for images.', mark: 'look', remedy: 'token' },
  ],
  [
    'does not hide a version that it has found before',
    { image, update, versionCheck: { state: VersionState.UNCHECKED, failTime: checkTime, reason: 'Docker Hub does not answer.' } },
    { title: 'Not checked since today 03:12', text: '2.5.0 is there. Docker Hub does not answer.', mark: 'look' },
  ],
  [
    'names a tag that nobody can compare',
    { image: 'registry.example.com:5000/wiki:nightly', versionCheck: { state: VersionState.INCOMPARABLE, checkTime, reason: 'It names no version.' } },
    { title: 'Cannot compare “nightly”', text: 'It names no version.', mark: 'look', remedy: 'tag' },
  ],
  [
    'names the beginning of a digest',
    { image: 'registry.example.com:5000/wiki@sha256:0123456789abcdef', versionCheck: { state: VersionState.INCOMPARABLE, reason: 'It names only a digest.' } },
    { title: 'Cannot compare “sha256:0123456789ab”', text: 'It names only a digest.', mark: 'look', remedy: 'tag' },
  ],
  [
    'offers a new build of a tag that nobody can compare',
    { image: 'example/wiki:nightly', update: rebuild, versionCheck: { state: VersionState.INCOMPARABLE, checkTime, reason: 'It names no version.' } },
    { title: 'nightly was built again', text: 'It names no version.', mark: 'better', remedy: 'tag' },
  ],
  ['knows an image of the node', { image, versionCheck: { state: VersionState.LOCAL, checkTime } }, { title: 'Built on this node', text: 'No registry has newer versions of it.', mark: 'none' }],
  [
    'warns about a version that may be from somebody else',
    { image, update: { ...update, doubt: 'It has no signature.' }, versionCheck: { state: VersionState.COMPARED, checkTime } },
    { title: '2.5.0 is there', text: 'Checked today 03:12', mark: 'wrong' },
  ],
  ['waits for the first check', { image, versionCheck: { state: VersionState.NEW } }, { title: 'Not checked yet', text: '', mark: 'none' }],
])('%s', (_, target, want) => {
  expect(newestVersionOf(create(ScanTargetSchema, target), 'photos')).toEqual(want)
})

function brief(target: MessageInitShape<typeof ScanTargetSchema>, newer?: string) {
  const { title, text, mark } = newestVersionOf(create(ScanTargetSchema, { image, ...target }), 'photos', { brief: true, newer }) ?? {}
  return [mark, title, text].filter(Boolean).join(' | ')
}

test('a brief answer leaves out the time of the check, and never why there is none', () => {
  expect(brief({ versionCheck: { state: VersionState.COMPARED, checkTime } })).toBe('good | The newest')
  expect(brief({ update, versionCheck: { state: VersionState.COMPARED, checkTime } })).toBe('better | 2.5.0 is there')
  expect(brief({ update, versionCheck: { state: VersionState.UNCHECKED, failTime: checkTime, reason: 'Docker Hub does not answer.' } })).toBe('look | Not checked since today 03:12 | 2.5.0 is there. Docker Hub does not answer.')
  expect(brief({ update: rebuild, versionCheck: { state: VersionState.INCOMPARABLE, checkTime, reason: 'It names no version.' } })).toBe('better | nightly was built again | It names no version.')
})

test('the next version of a database takes the place of what its page says, and never of why nobody has looked', () => {
  const next = (target: MessageInitShape<typeof ScanTargetSchema>) => brief({ image: 'postgres:18.1', ...target }, 'PostgreSQL 19')
  const databaseOffers = [{ app: 'photos', text: 'PostgreSQL 19 is there. Its data does not fit.' }]
  const reason = 'Docker Hub does not answer.'
  expect(next({ versionCheck: { state: VersionState.COMPARED, checkTime, databaseOffers } })).toBe('better | PostgreSQL 19 is there')
  expect(next({ update, versionCheck: { state: VersionState.COMPARED, checkTime, databaseOffers } })).toBe('better | 2.5.0 is there')
  expect(next({ versionCheck: { state: VersionState.UNCHECKED, failTime: checkTime, reason, databaseOffers } })).toBe('look | Not checked since today 03:12 | Docker Hub does not answer.')
  expect(next({ versionCheck: { state: VersionState.INCOMPARABLE, checkTime, reason: 'The registry does not have it any more.', databaseOffers } })).toBe('look | Cannot compare “18.1” | The registry does not have it any more.')
  expect(next({ update: rebuild, versionCheck: { state: VersionState.INCOMPARABLE, checkTime, reason: 'It names no version.' } })).toBe('better | nightly was built again | It names no version.')
})
