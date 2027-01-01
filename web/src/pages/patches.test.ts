import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { type Patch, PatchKind, PatchSchema } from '../gen/nodekeep/v1/security_pb'
import { harmless, newest, together } from './patches'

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

test('takes a newer image in place of the patches for the older one', () => {
  const patch = (id: string, target: string, kind: PatchKind, isHarmless = true) => create(PatchSchema, { id, target, kind, harmless: isHarmless })
  const all = [patch('photos', 'photos', PatchKind.VERSION), patch('zlib', 'photos', PatchKind.IMAGE_PACKAGE), patch('wiki', 'wiki', PatchKind.VERSION, false), patch('busybox', 'wiki', PatchKind.IMAGE_PACKAGE), patch('sudo', '@node', PatchKind.PACKAGE)]
  expect(harmless(all).map(({ id }) => id)).toEqual(['photos', 'busybox', 'sudo'])
  // Whoever chooses a new first number too gets it, and not the patch for the image that goes.
  expect(together(all).map(({ id }) => id)).toEqual(['photos', 'wiki', 'sudo'])
})
