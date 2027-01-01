import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { RunSchema } from '../gen/nodekeep/v1/change_pb'
import { receiptText } from './receipts'

test('a receipt says what is done, and until when it can come back', () => {
  const kept = create(RunSchema, { title: 'Remove Recipes', keptUntil: timestampFromDate(new Date(2027, 0, 7, 12)) })
  const doing = { key: 1, word: 'Remove' } as const
  expect(receiptText({ ...doing, done: create(RunSchema) })).toBe('Removed.')
  expect(receiptText({ ...doing, done: kept })).toBe('Removed. Kept until 7 January.')
  expect(receiptText({ ...doing, done: kept, away: true })).toBe('Remove Recipes: done. Kept until 7 January.')
})
