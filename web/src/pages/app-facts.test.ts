import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { AppSchema, AppVolumeSchema } from '../gen/nodekeep/v1/app_pb'
import { BackupItemSchema } from '../gen/nodekeep/v1/backup_pb'
import { PatchSchema, ScanTargetSchema } from '../gen/nodekeep/v1/security_pb'
import { closedBy, dataText, isUnreadable, lastBackup, riskOf, warningOfRisk, worstOf } from './app-facts'

const on = (date: number) => timestampFromDate(new Date(2026, 11, date, 3))

test('a file that is only refused still says where the data is', () => {
  const error = 'It is refused.'
  const volumes = [create(AppVolumeSchema, { name: 'photos_data' })]
  expect([{ composition: { error } }, { composition: { error }, volumes }, { composition: {} }].map((app) => isUnreadable(create(AppSchema, app)))).toEqual([true, false, false])
})

test('the risk of an app is the highest one of its images', () => {
  expect(riskOf([create(ScanTargetSchema, { risk: 0 })])).toBeUndefined()
  const scanTime = on(1)
  expect(riskOf([create(ScanTargetSchema, { scanTime, risk: 78, critical: 1, high: 2 }), create(ScanTargetSchema, { scanTime, risk: 20, low: 1 })])).toEqual({ risk: 78, cves: 4 })
  expect([warningOfRisk(78), warningOfRisk(50), warningOfRisk(49), warningOfRisk()]).toEqual(['wrong', 'look', undefined, undefined])
})

test('only what closes something counts among the newer versions', () => {
  const update = (target: string, to: string, critical = 0) => create(PatchSchema, { id: target + to, target, to, critical })
  expect(closedBy([update('photos', '2.4.1', 2), update('postgres', '18.2')], 3)).toBe('2.4.1 closes 2 of them')
  expect(closedBy([update('photos', '2.4.1', 3)], 3)).toBe('2.4.1 closes all of them')
  expect(closedBy([update('photos', '2.4.1', 1)], 1)).toBe('2.4.1 closes it')
  expect(closedBy([update('photos', '2.4.1', 2), update('postgres', '18.2', 1)], 4)).toBe('2 updates close 3 of them')
  expect(closedBy([update('postgres', '18.2')], 3)).toBe('')
})

test('folders count only for an app without volumes', () => {
  const volumes = [create(AppVolumeSchema, { name: 'photos_data' }), create(AppVolumeSchema, { name: '/srv/import', folder: true })]
  expect(dataText(volumes)).toBe('1 volume')
  expect(dataText(volumes, { photos_data: 1024n ** 3n, '/srv/import': 5n })).toBe('1.0 GB in 1 volume')
  expect(dataText(volumes.slice(1), { '/srv/import': 1024n ** 3n })).toBe('1.0 GB in 1 folder')
  expect(dataText([])).toBe('None')
})

test('the last backup says what is wrong with it', () => {
  const item = (rest: object) => create(BackupItemSchema, { backups: [{ createTime: on(12) }], ...rest })
  const marks = [lastBackup(undefined, false), lastBackup(undefined, true), lastBackup(item({ problem: 'The disk is full.' }), true), lastBackup(item({ overdue: true }), true), lastBackup(item({ backups: [{ createTime: on(12), testTime: on(13), testProblem: 'A file is missing.' }] }), true), lastBackup(item({}), true)]
  expect(marks.map(({ mark }) => mark)).toEqual(['look', undefined, 'wrong', 'look', 'wrong', undefined])
})

test('the worst sign is the one of the tab', () => {
  expect([worstOf(['good', 'look', 'wrong']), worstOf(['good', 'look']), worstOf(['good', undefined])]).toEqual(['wrong', 'look', undefined])
})
