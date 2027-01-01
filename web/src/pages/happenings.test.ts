import { create, type MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { expect, test } from 'vitest'
import { RunStatus, StepStatus } from '../gen/nodekeep/v1/change_pb'
import { HistoryEntrySchema, HistoryKind } from '../gen/nodekeep/v1/history_pb'
import { happeningOf } from './happenings'

const jobs = [{ name: 'backup', settings: { title: 'Backup' } }] as Parameters<typeof happeningOf>[1]
const now = new Date()
const today = new Date(now.getFullYear(), now.getMonth(), now.getDate(), 3, 0)

const read = (entry: MessageInitShape<typeof HistoryEntrySchema>) => {
  const all = happeningOf(create(HistoryEntrySchema, { time: timestampFromDate(today), actor: 'Alex Example (1)', ...entry } as MessageInitShape<typeof HistoryEntrySchema>), jobs)
  return all && [all.mark ?? '', all.title, all.by, all.label].join(' | ')
}

test.each<[string, MessageInitShape<typeof HistoryEntrySchema>, string]>([
  ['a change', { title: 'Stop Photos', run: { id: 'a', title: 'Stop Photos', status: RunStatus.SUCCEEDED } }, ' | Stop Photos | Alex Example | Stop Photos 03:00'],
  ['a change that somebody took back', { title: 'Stop Photos', run: { id: 'a', status: RunStatus.SUCCEEDED, undoneByRunId: 'b' } }, ' | Stop Photos | Alex Example, undone | Stop Photos 03:00'],
  ['a run in progress', { title: 'Update Photos', run: { id: 'a', status: RunStatus.RUNNING } }, 'running | Update Photos is running | Alex Example | Update Photos 03:00'],
  ['a run that failed', { title: 'Update Photos', run: { id: 'a', status: RunStatus.FAILED, steps: [{ status: StepStatus.DONE }, { status: StepStatus.FAILED }, {}] } }, 'wrong | Update Photos failed at step 2 of 3 | Alex Example | Update Photos failed 03:00'],
  ['a run that failed and went back', { title: 'Release Recipes', run: { id: 'a', status: RunStatus.FAILED, steps: [{ status: StepStatus.UNDONE }, { status: StepStatus.FAILED }, { status: StepStatus.PENDING }, { status: StepStatus.DONE, goesBack: true }] } }, 'wrong | Release Recipes failed at step 2 of 3 | Alex Example | Release Recipes failed 03:00'],
  ['a job with what came out of it', { title: 'Back up everything', actor: 'Schedule', run: { id: 'a', job: 'backup', status: RunStatus.SUCCEEDED, summary: 'Backed up 6 apps. It took 2.5 GB.' } }, ' | Backed up 6 apps | Job Backup | Backup 03:00'],
  ['a sign-in', { title: 'Signed in', kind: HistoryKind.SIGN_IN, detail: 'Safari on iPhone, from 192.168.1.37. Nobody has seen this device before.' }, ' | Signed in | Alex Example, from 192.168.1.37 | Alex signed in 03:00'],
  ['a refusal', { title: 'photos.home.example.test', kind: HistoryKind.SIGN_IN, denied: true, detail: 'None of their groups may open it.' }, 'wrong | photos.home.example.test was refused | Alex Example | Alex was refused 03:00'],
  ['a long title', { title: 'Add the secret SMTP_PASSWORD to Photos' }, ' | Add the secret SMTP_PASSWORD to Photos | Alex Example | Add the secret SMTP_PAS… 03:00'],
])('tells %s', (_, entry, want) => expect(read(entry)).toBe(want))
