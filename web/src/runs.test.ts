import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { RunSchema, RunStatus, StepStatus, SubjectKind } from './gen/nodekeep/v1/change_pb'
import { afterNews, doingOf, isAbout, isRestarting, nothing, stepOf } from './runs'

const { DONE, RUNNING, PENDING } = StepStatus
const { SUCCEEDED, FAILED } = RunStatus
const run = (id: string, more: MessageInitShape<typeof RunSchema> = {}) => create(RunSchema, { id, status: RunStatus.RUNNING, ...more })
const ended = (id: string, at: number, more: MessageInitShape<typeof RunSchema> = {}) => run(id, { status: SUCCEEDED, endTime: timestampFromMs(at * 1000), ...more })

/** What is known after the first news of a connection, and all that come later. */
const after = (...news: ReturnType<typeof run>[][]) => news.reduce((activity, news, index) => afterNews(activity, news, index === 0), nothing)
const ids = (runs: readonly { id: string }[]) => runs.map(({ id }) => id)

test('has the runs in progress once, and the others by their end', () => {
  const { running, ended: over } = after([run('1'), run('2'), ended('3', 30)], [run('1')], [ended('2', 40)])
  expect(ids(running)).toEqual(['1'])
  expect(ids(over)).toEqual(['2', '3'])
})

test('begins anew with a new connection', () => {
  const { running, ended: over } = afterNews(after([run('1'), ended('2', 20)]), [run('3')], true)
  expect([ids(running), ids(over)]).toEqual([['3'], []])
})

test('late news do not bring a run back', () => {
  expect(after([run('1')], [ended('1', 10)], [run('1')]).running).toEqual([])
})

test('leaves out the parts of other runs, and jobs that have done their work', () => {
  const { running, ended: over } = after([run('1'), run('2', { parentRunId: '1' })], [ended('2', 10, { parentRunId: '1' }), ended('3', 11, { actor: 'Schedule' }), ended('4', 12, { actor: 'Schedule', status: FAILED })])
  expect([ids(running), ids(over)]).toEqual([['1'], ['4']])
})

test('remembers what has failed while the page was open', () => {
  const before = after([run('1'), ended('2', 20, { status: FAILED })], [ended('3', 30, { status: FAILED })])
  expect(before.failed).toEqual(['3'])
  // The first run has failed while the connection was lost.
  const later = afterNews(before, [ended('1', 40, { status: FAILED }), ended('3', 30, { status: FAILED })], true)
  expect([later.failed, later.last?.id]).toEqual([['3', '1'], '1'])
})

test('Nodekeep only restarts if nobody tells anything, and a run explains that', () => {
  const activity = after([run('1', { change: 'update_nodekeep' })])
  expect([isRestarting(activity), isRestarting({ ...activity, lost: true }), isRestarting({ ...nothing, lost: true })]).toEqual([false, true, false])
})

test('is at a step that there is', () => {
  const at = (...steps: StepStatus[]) => stepOf(run('1', { steps: steps.map((status) => ({ status })) }))
  expect([at(DONE, DONE, RUNNING, PENDING), at(PENDING, PENDING), at(DONE, DONE), at()]).toEqual([3, 1, 2, 0])
})

test('says what a run does', () => {
  const version = { label: 'Version', before: '2.4.0', after: '2.4.1' }
  expect(doingOf(run('1', { change: 'set_app_version', differences: [version] }))).toBe('Updating to 2.4.1')
  expect(doingOf(run('1', { change: 'update_workloads', differences: [version, version] }))).toBe('Updating')
  expect(doingOf(run('1', { change: 'remove_app' }))).toBe('Removing')
  expect(doingOf(run('1', { change: 'set_route' }))).toBe('Changing')
})

test('is about what it changes', () => {
  const restart = run('1', { subjects: [{ kind: SubjectKind.WORKLOAD, name: 'photos' }] })
  expect([isAbout(restart, { kind: SubjectKind.WORKLOAD, name: 'photos' }), isAbout(restart, { kind: SubjectKind.CONTAINER, name: 'photos' }), isAbout(restart)]).toEqual([true, false, false])
})
