import { create } from '@bufbuild/protobuf'
import { durationFromMs } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { RecordingEventSchema } from '../gen/nodekeep/v1/terminal_pb'
import { pauses, wholeOf } from './replay'

const at = (...times: number[]) => times.map((time) => create(RecordingEventSchema, { offset: durationFromMs(time) }))

test('plays what was typed as fast as it was, and shortens a long pause', () => {
  expect(pauses(at(0, 200, 200, 60_000, 60_100))).toEqual([0, 200, 0, 1000, 100])
})

test('keeps what a program has wiped, and ends with the largest window', () => {
  const window = (columns: number, rows: number) => create(RecordingEventSchema, { columns, rows })
  const output = (text: string) => create(RecordingEventSchema, { output: text })
  const erase = '\u001b[2J\u001b[H'
  const shown = wholeOf([window(80, 24), output('one\u001b[H\u001b'), output('[2J\u001b[3Jtwo\u001b[?1049h'), output('vi\u001b[?1049l'), window(140, 30), output('\u001bcthree\u001b[H\u001b[J'), window(20, 5)])
  expect(shown.map(({ output, columns, rows }) => output || [columns, rows])).toEqual([[80, 24], `one\u001b[H\u001b[2Jtwo${erase}vi${erase}`, [140, 30], `${erase}three${erase}`, [20, 5], [140, 30]])
})
