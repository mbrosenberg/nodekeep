import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { GetSecretResponseSchema, SecretSchema } from '../gen/nodekeep/v1/secret_pb'
import { lastRead, readersOf } from './secret-texts'

test('says who reads a secret, and how often only if there is a log', () => {
  const secret = { path: 'apps/photos', name: 'TOKEN', owner: 'Photos' }
  const now = Date.UTC(2027, 0, 31)
  const asked = (more: object) => readersOf(create(GetSecretResponseSchema, { secret, asks: true, ...more }), now)
  expect(asked({ reads: 2, refusedReads: 1, readStartTime: timestampFromDate(new Date(Date.UTC(2027, 0, 1))) })).toBe('Photos asks OpenBao itself. 2 reads in 30 days, and 1 refused.')
  expect(asked({})).toBe('Photos asks OpenBao itself.')
})

test('says that nobody has read a secret yet only if somebody could', () => {
  const secret = (path: string, ...containers: string[]) => create(SecretSchema, { path, containers })
  expect(lastRead(secret('apps/photos'))).toBe('Not yet')
  expect(lastRead(secret('platform/pocket-id', 'pocket-id'))).toBe('Not yet')
  expect(lastRead(secret('platform/github'))).toBe('When Nodekeep needs it')
})
