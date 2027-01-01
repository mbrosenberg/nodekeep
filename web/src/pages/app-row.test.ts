import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { RunSchema, RunStatus, StepStatus, SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { ScanTargetSchema } from '../gen/nodekeep/v1/security_pb'
import { ContainerSchema, ContainerState, WorkloadSchema } from '../gen/nodekeep/v1/workload_pb'
import { failedUpdateOf, mainOf, runsFor, stateOfApp, summaryOf } from './app-row'

const running = (status: string, name = 'web') => create(ContainerSchema, { name, status, state: ContainerState.RUNNING })
const stopped = (name = 'web') => create(ContainerSchema, { name, status: 'Exited (0) 2 days ago', state: ContainerState.EXITED })
const old = timestampFromDate(new Date(new Date().getFullYear() - 1, 2, 3, 9, 30))

test('tells how long the last container has run', () => {
  expect(runsFor([running('Up 41 days (healthy)'), running('Up 5 weeks')])).toBe('5 weeks')
  expect(runsFor([running('Up 41 days'), running('Up About an hour')])).toBe('about an hour')
  expect(runsFor([running('Up Less than a second')])).toBe('less than a second')
  expect(runsFor([stopped(), running('Up 3 minutes')])).toBe('3 minutes')
  expect(runsFor([stopped()])).toBe('')
})

test('says who has stopped an app, and when', () => {
  const app = (more: object) => create(WorkloadSchema, { containers: [stopped()], stopTime: old, ...more })
  expect(stateOfApp(app({ stoppedBy: 'Alex Example (user-alex)', stoppedByUser: true }))).toMatchObject({ mark: 'off', text: 'Stopped by you', more: expect.stringMatching(/^on 3 March/) })
  expect(stateOfApp(app({ stoppedBy: 'Sam Example (user-sam)' })).text).toBe('Stopped by Sam Example')
  expect(stateOfApp(app({})).text).toBe('Stopped')
  expect(stateOfApp(app({ containers: [running('Up 2 days')], stopTime: undefined }))).toEqual({ mark: 'good', text: 'Runs', more: 'for 2 days' })
  expect(stateOfApp(app({ containers: [running('Up 2 days')], stopTime: undefined, problem: 'It does not answer' }))).toMatchObject({ mark: 'wrong', more: 'It does not answer' })
})

test('takes the version of the container that people open', () => {
  const app = create(WorkloadSchema, { containers: [running('', 'photos-db'), running('', 'photos-web')], routes: [{ host: 'photos.home.example.test', container: 'photos-web' }] })
  expect(mainOf(app)?.name).toBe('photos-web')
  expect(mainOf(create(WorkloadSchema, { ...app, routes: [] }))?.name).toBe('photos-db')
})

test('remembers an update that went back, until another one worked', () => {
  const update = (id: string, status: RunStatus, back: boolean) =>
    create(RunSchema, { id, status, change: 'set_app_version', endTime: old, subjects: [{ kind: SubjectKind.WORKLOAD, name: 'recipes' }], differences: [{ before: '1.9.2', after: '1.10.0' }], steps: [{ title: 'Start', status: StepStatus.FAILED }, { title: 'Go back', goesBack: back, status: StepStatus.DONE }] })
  const failed = update('1', RunStatus.FAILED, true)
  expect(failedUpdateOf([failed], 'recipes')).toMatchObject({ id: '1', text: expect.stringMatching(/^1\.10\.0 went back /) })
  expect(failedUpdateOf([failed], 'photos')).toBeUndefined()
  expect(failedUpdateOf([update('2', RunStatus.SUCCEEDED, false), failed], 'recipes')).toBeUndefined()
})

test('sums the apps up', () => {
  const app = (name: string, ...containers: ReturnType<typeof running>[]) => create(WorkloadSchema, { name, containers })
  const target = create(ScanTargetSchema, { workloads: ['a'], versionCheck: { checkTime: old } })
  expect(summaryOf([], [])).toBeUndefined()
  expect(summaryOf([app('a', running('Up 2 days')), app('b', stopped())], [target])).toMatch(/^2 apps, 1 runs\. Looked for new versions 3 March/)
  expect(summaryOf([app('a', running('Up 2 days'))], [])).toBe('1 app, and it runs. Nodekeep has not looked for new versions yet.')
  expect(summaryOf([app('a', stopped()), app('b', stopped())], [])).toMatch(/^2 apps, none runs\./)
})
