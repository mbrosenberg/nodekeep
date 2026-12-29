import { useState } from 'react'
import { applyBaseline, checkBaseline, type Baseline, type BaselineControl } from '../api/client'
import { Cell, Row, Table, type Column } from '../components/Table'
import { Button, Card, Empty, ErrorLine, Fact, Message, Pill } from '../components/ui'
import { useProtectedJob, useStartJob } from '../lib/actions'
import { matches } from '../lib/filter'
import { dayAndTime } from '../lib/format'
import { baselineState, controlStates, useBaseline } from '../lib/maintenance'
import { JobProgress } from './JobProgress'
import { StepUpBadge } from './StepUpBadge'
import { StepUpModal } from './StepUpModal'

const columns: Column[] = [
  { title: 'Control', width: 'w-[32%]' },
  { title: 'Category', width: 'w-[13%]' },
  { title: 'Summary' },
  { title: 'Status', width: 'w-[12%]', right: true },
]

function ControlRow({ control }: { control: BaselineControl }) {
  const state = controlStates[control.status]
  return (
    <Row>
      <Cell label="Control" place="title">
        <b className="block text-[13px] font-semibold">{control.name}</b>
      </Cell>
      <Cell label="Category">
        <span className="text-[12.5px] text-muted">{control.category}</span>
      </Cell>
      <Cell label="Summary">
        <span className="text-[12.5px] text-muted [overflow-wrap:anywhere]">{control.summary || '–'}</span>
      </Cell>
      <Cell label="Status" place="status">
        <div className="lg:text-right">
          <Pill tone={state.tone}>{state.label}</Pill>
        </div>
      </Cell>
    </Row>
  )
}

function When({ at }: { at: string | null }) {
  return at === null ? <span className="text-faint">Never</span> : <time dateTime={at}>{dayAndTime(at)}</time>
}

function BaselineFacts({ baseline }: { baseline: Baseline }) {
  const passed = baseline.controls.filter(({ status }) => status === 'pass').length
  return (
    <div className="grid border-b border-line lg:grid-cols-2 lg:divide-x lg:divide-line">
      <dl className="max-lg:border-b max-lg:border-line">
        <Fact name="Playbook">
          <span className="font-mono text-xs">{baseline.playbook}</span>
        </Fact>
        <Fact name="Controls">{`${passed} of ${baseline.controls.length} pass`}</Fact>
      </dl>
      <dl>
        <Fact name="Last checked">
          <When at={baseline.last_checked_at} />
        </Fact>
        <Fact name="Last applied">
          <When at={baseline.last_applied_at} />
        </Fact>
      </dl>
    </div>
  )
}

/** Compares the host with an Ansible playbook, and applies it after a step-up. */
export function BaselineCard({ query, onApply }: { query: string; onApply: () => void }) {
  const { data: baseline, error } = useBaseline()
  const check = useStartJob('baseline.check')
  const apply = useProtectedJob('baseline.apply')
  const [latest, setLatest] = useState<'check' | 'apply'>('check')
  const configured = baseline !== undefined && baseline.playbook !== ''
  const usable = configured && baseline.runner.status !== 'unavailable'
  const disabled = !usable || check.busy || apply.busy
  const state = baseline && baselineState(baseline)
  const shown = baseline?.controls.filter(({ name, category, status, summary }) => matches(query, [name, category, status, summary])) ?? []
  return (
    <Card
      title="Host baseline"
      note="Ansible"
      actions={
        <>
          {state && <Pill tone={state.tone}>{state.label}</Pill>}
          {usable && <StepUpBadge key={apply.validUntil} validUntil={apply.validUntil} />}
          <Button
            disabled={disabled}
            onClick={() => {
              setLatest('check')
              void check.start(checkBaseline)
            }}
          >
            {check.busy ? 'Checking…' : 'Check baseline'}
          </Button>
          <Button
            kind="primary"
            icon="lock"
            disabled={disabled}
            onClick={() => {
              onApply()
              setLatest('apply')
              void apply.start(applyBaseline)
            }}
          >
            {apply.busy ? 'Applying…' : 'Apply baseline'}
          </Button>
        </>
      }
    >
      <JobProgress job={apply.busy || (latest === 'apply' && !check.busy) ? apply : check} />
      {error && <ErrorLine>{error}</ErrorLine>}
      {!baseline && !error && <Empty>Loading the baseline…</Empty>}
      {baseline && !configured && (
        <p className="px-4 py-5 text-[13px] text-muted">
          No baseline is set up. Start nodekeep-agent with <code className="font-mono text-ink">--baseline-dir</code> to compare this host with an Ansible
          playbook. The installation guide explains how.
        </p>
      )}
      {configured && (
        <>
          {baseline.runner.message && <Message>{baseline.runner.message}</Message>}
          <BaselineFacts baseline={baseline} />
          {shown.length === 0 ? (
            <Empty>{baseline.controls.length === 0 ? 'The playbook has no controls.' : 'No control matches the filter.'}</Empty>
          ) : (
            <Table label="Controls of the host baseline" columns={columns}>
              {shown.map((control) => (
                <ControlRow key={control.id} control={control} />
              ))}
            </Table>
          )}
          {usable && (
            <p className="border-t border-line px-4 py-3 text-[12.5px] text-faint">
              A check changes nothing. Applying the playbook can restart SSH, Docker, and therefore containers.
            </p>
          )}
        </>
      )}
      {apply.request && <StepUpModal key={apply.request.id} request={apply.request} />}
    </Card>
  )
}
