import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { RunSchema, RunStatus } from '../gen/nodekeep/v1/change_pb'
import { HistoryEntrySchema } from '../gen/nodekeep/v1/history_pb'
import { eventsOfApp, eventsOfNode } from './load-events'

const run = (id: string, change: string, hour: number, rest: object = {}) => create(RunSchema, { id, change, status: RunStatus.SUCCEEDED, startTime: timestampFromDate(new Date(2026, 11, 12, hour)), ...rest })
const entries = [run('a', 'set_app_version', 14), run('b', 'back_up', 3), run('c', 'back_up', 13, { parentRunId: 'a' }), run('d', 'restart', 9, { status: RunStatus.FAILED }), run('e', 'set_app_source', 8), run('f', 'edit_app', 6, { undoneByRunId: 'g' }), run('g', 'undo_run', 7), run('h', 'undo_run', 5), run('i', 'scan', 4)].map((run) => create(HistoryEntrySchema, { run }))
const labels = (events: { label: string }[]) => events.map(({ label }) => label)

test('a day shows its backup, and what starts containers', () => {
  const { all, starts } = eventsOfApp(entries, [], 1)
  expect(labels(all)).toEqual(['Update 14:00', 'Backup 03:00', 'Restart failed 09:00', 'Change 06:00', 'Undo 07:00'])
  expect(labels(starts)).toEqual(['Update 14:00', 'Restart failed 09:00', 'Change 06:00', 'Undo 07:00'])
})

test('a month shows no backups', () => {
  expect(labels(eventsOfApp(entries, [], 30).all)).toEqual(['Update 12 Dec', 'Restart failed 12 Dec', 'Change 12 Dec', 'Undo 12 Dec'])
})

test('what goes on is there once', () => {
  const running = run('a', 'set_app_version', 14, { status: RunStatus.RUNNING })
  expect(eventsOfApp(entries.slice(0, 2), [running], 1).all.map(({ key, isLive }) => [key, isLive])).toEqual([['a', true], ['b', false]])
})

test('the node shows only what costs it something', () => {
  const nodes = [
    run('a', 'back_up', 3),
    run('b', 'scan', 4, { title: 'Scan everything' }),
    run('c', 'scan', 5, { title: 'Look for new versions' }),
    run('d', 'restart_node', 6),
    run('e', 'update_workloads', 7, { status: RunStatus.FAILED }),
    run('f', 'save_job', 8),
    run('g', 'restart', 8),
    run('h', 'clean_up', 9, { parentRunId: 'other' }),
    run('i', 'clean_up', 9, { status: RunStatus.CANCELED }),
  ].map((run) => create(HistoryEntrySchema, { run }))
  const live = run('j', 'clean_up', 10, { status: RunStatus.RUNNING })
  const signIn = create(HistoryEntrySchema, { title: 'Signed in' })
  expect(labels(eventsOfNode([...nodes, signIn], [live], 1))).toEqual(['Clean-up 10:00', 'Backup 03:00', 'Scan 04:00', 'Restart 06:00', 'Update failed 07:00'])
  expect(labels(eventsOfNode(nodes, [], 7))).toEqual(['Restart 12 Dec', 'Update failed 12 Dec'])
})
