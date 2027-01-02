import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { type BackupItemSchema, type BackupTarget, BackupTargetSchema, GetBackupsResponseSchema } from '../gen/nodekeep/v1/backup_pb'
import { describePlace } from './backup-place'
import { stateOf } from './backup-state'

const today = new Date()
today.setHours(3, 0, 0, 0)
const night = timestampFromDate(today)
const later = timestampFromDate(new Date(today.getTime() + 60_000))

const photos = { name: 'photos', title: 'Photos', present: true, backups: [{ id: 'a', createTime: night }] }
const node = { name: '@node', title: 'Nodekeep', present: true, backups: [{ id: 'b', createTime: night }] }
const second = { target: { title: '/copies on USB disk' } }
const place = (items: MessageInitShape<typeof BackupItemSchema>[], rest: { problem?: string; second?: { target: { title: string }; problem?: string } } = {}) => create(GetBackupsResponseSchema, { target: { title: '/nodekeep on USB disk' }, items, ...rest })

test('says that the backups work once a restore was tested', () => {
  expect(stateOf(place([photos, node]))).toEqual({ mark: 'good', title: 'Everything has a backup', text: 'Backed up 1 app and Nodekeep today 03:00. None of these backups was tested yet.' })
  // One before a change is not that of the night.
  const tested = { ...photos, backups: [{ id: 'c', createTime: later, beforeChange: true }, { id: 'a', createTime: night, testTime: night }] }
  expect(stateOf(place([tested, node], { second }))).toEqual({ mark: 'good', title: 'Your backups work', text: 'Backed up 1 app and Nodekeep today 03:00, to 2 places. The restore test passed.' })
  // What was backed up alone says nothing about the others, and neither does what was removed.
  const wiki = { name: 'wiki', title: 'Wiki', present: true, backups: [{ id: 'd', createTime: later }] }
  const gone = { name: 'notes', title: 'Notes', present: false, backups: [{ id: 'e', createTime: timestampFromDate(new Date(0)) }] }
  expect(stateOf(place([wiki, photos, { ...node, backups: [{ id: 'b', createTime: later }] }, gone])).text).toMatch(/^Backed up 2 apps and Nodekeep today 03:00\. /)
  // A test at another place says nothing about the backups at this one.
  expect(stateOf(place([{ ...photos, attempts: [{ time: night, testTime: night }] }])).title).toBe('Everything has a backup')
})

test.each([
  ['a place that does not answer', place([photos], { problem: 'The disk is not there.' }), 'wrong', 'The backups cannot be read', 'backUp'],
  ['a broken first place', place([photos], { problem: 'The disk is not there.', second }), 'wrong', 'The backups cannot be read', 'swap'],
  ['a backup that has failed', place([{ ...photos, problem: 'The disk is full.' }, node]), 'wrong', 'The last backup of Photos has failed', 'backUp'],
  ['copies that are missing', place([photos, node], { second: { ...second, problem: 'It does not answer.' } }), 'wrong', 'The copies at /copies on USB disk are not up to date', 'backUp'],
  ['a damaged backup', place([{ ...photos, backups: [{ id: 'a', createTime: night, testTime: night, testProblem: 'It is damaged.' }] }]), 'wrong', 'The backup of Photos cannot be restored', 'backUp'],
  ['no backup', place([{ ...photos, backups: [] }]), 'look', 'There is no backup yet', 'backUp'],
  ['an old backup', place([{ ...photos, overdue: true }]), 'look', 'The last backup of Photos is too old', 'backUp'],
  ['a new app', place([{ ...photos, backups: [] }, node]), 'look', 'There is no backup of Photos yet', 'backUp'],
  ['an app that was only changed', place([{ ...photos, backups: [{ id: 'a', createTime: night, beforeChange: true, testTime: night }] }, node]), 'look', 'There is no backup of Photos yet', 'backUp'],
])('says what is wrong with %s', (_, backups, mark, title, action) => expect(stateOf(backups)).toMatchObject({ mark, title, action }))

test('says that the job is off if the backups are too old', () => {
  const old = place([{ ...photos, overdue: true }])
  expect(stateOf(old, true).text).toBeUndefined()
  expect(stateOf(old, false).text).toBe('The job for the backups is off.')
})

test.each<[MessageInitShape<typeof BackupTargetSchema>, ReturnType<typeof describePlace>]>([
  [{ title: '/nodekeep on USB disk backup', place: { case: 'folder', value: { disk: 'x', diskName: 'USB disk backup', path: '/nodekeep' } } }, { name: 'USB disk backup', kind: 'A disk on this node', folder: '/nodekeep' }],
  [{ title: '/mnt/backup on this node', place: { case: 'folder', value: { path: '/mnt/backup' } } }, { name: '/mnt/backup', kind: 'A folder of this node', folder: '' }],
  [{ title: 'nodekeep on nas.example.net', place: { case: 'server', value: { host: 'nas.example.net', path: 'nodekeep' } } }, { name: 'nas.example.net', kind: 'A server, over SFTP', folder: 'nodekeep' }],
  [{ title: 'home/x at s3.example.net', place: { case: 'bucket', value: { endpoint: 'https://s3.example.net', name: 'home', path: 'x' } } }, { name: 'home', kind: 'A bucket at s3.example.net', folder: 'x' }],
  [{ title: 'backup.example.net:8000/home', place: { case: 'restUrl', value: 'https://backup.example.net:8000/home' } }, { name: 'backup.example.net:8000/home', kind: 'A REST server of restic', folder: '' }],
])('describes a place', (target, want) => expect(describePlace(create(BackupTargetSchema, target) as BackupTarget)).toEqual(want))
