import { create } from '@bufbuild/protobuf'
import { durationFromMs } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { RecordingEventSchema } from '../gen/nodekeep/v1/terminal_pb'
import { pauses } from './replay'

const at = (...times: number[]) => times.map((time) => create(RecordingEventSchema, { offset: durationFromMs(time) }))

test('plays what was typed as fast as it was, and shortens a long pause', () => {
  expect(pauses(at(0, 200, 200, 60_000, 60_100))).toEqual([0, 200, 0, 1000, 100])
})
