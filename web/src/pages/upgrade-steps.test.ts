import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { GetDatabaseUpgradeResponseSchema } from '../gen/nodekeep/v1/database_pb'
import { stepsOf } from './upgrade-steps'

const upgrade = { appTitle: 'Photos', newer: { title: 'PostgreSQL 18.1' } }
const times = { writeSeconds: 15, readSeconds: 40, compareSeconds: 10 }

test('begins with a backup only if there is a place for one', () => {
  expect(stepsOf(create(GetDatabaseUpgradeResponseSchema, { ...upgrade, backup: true })).map(({ title }) => title)).toEqual([
    'Back up Photos',
    'Stop Photos, write everything out',
    'Start PostgreSQL 18.1 with an empty volume and read it in',
    'Compare tables and rows, start Photos',
    'Keep the old data until you remove it',
  ])
  expect(stepsOf(create(GetDatabaseUpgradeResponseSchema, upgrade))[0]?.title).toBe('Stop Photos, write everything out')
})

test('knows how long it takes from a test that worked', () => {
  const secondsOf = (problem: string) => stepsOf(create(GetDatabaseUpgradeResponseSchema, { ...upgrade, test: { ...times, problem } })).map(({ seconds }) => seconds)
  expect(secondsOf('')).toEqual([15, 40, 10, undefined])
  expect(secondsOf('It has no extension vector.')).toEqual([undefined, undefined, undefined, undefined])
})
