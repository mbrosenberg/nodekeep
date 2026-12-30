import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { type Patch, PatchSchema } from '../gen/nodekeep/v1/security_pb'
import { newest } from './patches'

const small = create(PatchSchema, { id: 'small' })
const major = create(PatchSchema, { id: 'major', major: true })
const doubted = create(PatchSchema, { id: 'doubted', doubt: 'Nobody has signed this one.' })

test.each<[string, Patch[], Patch[]]>([
  ['takes a new first number if there is nothing else', [major], [major]],
  ['leaves a new first number out', [small, major], [small]],
  ['leaves out what is in doubt', [small, doubted], [small]],
  ['takes no new first number instead of what is in doubt', [doubted, major], []],
])('%s', (_, updates, want) => {
  expect(newest(updates)).toEqual(want)
})
