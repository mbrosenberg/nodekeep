import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { PlaybookVariableSchema } from '../gen/nodekeep/v1/automation_pb'
import { missingIn, truthOf, valuesFor } from './variable-values'

const variables = [create(PlaybookVariableSchema, { name: 'app', required: true }), create(PlaybookVariableSchema, { name: 'address' })]

test('a value goes with its variable', () => {
  expect(valuesFor(variables, { app: 'photos', shop_app: 'photos', address: '' })).toEqual({ app: 'photos' })
})

test('only a variable that needs a value misses one', () => {
  expect(missingIn(variables, {})?.name).toBe('app')
  expect(missingIn(variables, { app: ' ' })?.name).toBe('app')
  expect(missingIn(variables, { app: 'photos' })).toBeUndefined()
})

test('reads a switch as Ansible does', () => {
  expect(['yes', 'True', 'off', 'maybe', ''].map(truthOf)).toEqual([true, true, false, undefined, undefined])
})
