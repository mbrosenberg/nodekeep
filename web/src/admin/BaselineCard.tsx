import { useState } from 'react'
import { applyBaseline, checkBaseline, type BaselineControl } from '../api/client'
import { Button, Card, Disclosure, Empty, ErrorLine, Message, Pill } from '../components/ui'
import { useProtectedJob, useStartJob } from '../lib/actions'
import { ago } from '../lib/format'
import { baselineState, controlStates, useBaseline } from '../lib/maintenance'
import { JobProgress } from './JobProgress'
import { StepUpBadge } from './StepUpBadge'
import { StepUpModal } from './StepUpModal'

function ControlRow({ control }: { control: BaselineControl }) {
  const state = controlStates[control.status]
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1.5 border-b border-line/60 px-4 py-3 last:border-b-0 lg:px-5">
      <div className="min-w-0 flex-1 basis-56">
        <b className="block text-[13px] font-medium">{control.name}</b>
        <span className="block text-[12.5px] text-faint [overflow-wrap:anywhere]">
          {control.category}
          {control.summary && ` · ${control.summary}`}
        </span>
      </div>
      <Pill tone={state.tone}>{state.label}</Pill>
    </li>
  )
}

function When({ at }: { at: string | null }) {
  return at === null ? 'never' : <time dateTime={at}>{ago(at)}</time>
}

/**
 * Compares the host with an Ansible playbook, and applies it after a step-up.
 * Controls that need attention are listed, and those that pass are behind one line.
 */
export function BaselineCard({ onApply }: { onApply: () => void }) {
  const { data: baseline, error } = useBaseline()
  const check = useStartJob('baseline.check')
  const apply = useProtectedJob('baseline.apply')
  const [latest, setLatest] = useState<'check' | 'apply'>('check')
  const configured = baseline !== undefined && baseline.playbook !== ''
  const usable = configured && baseline.runner.status !== 'unavailable'
  const disabled = !usable || check.busy || apply.busy
  const state = baseline && baselineState(baseline)
  const controls = baseline?.controls ?? []
  const passing = controls.filter(({ status }) => status === 'pass')
  const attention = controls.filter(({ status }) => status !== 'pass')
  const counted = ['drifted', 'failed', 'unknown'].flatMap((status) => {
    const number = attention.filter((control) => control.status === status).length
    return number > 0 ? [`${number} ${status}`] : []
  })
  return (
    <Card
      title="Host baseline"
      note="Ansible"
      actions={
        <>
          {state && state.tone !== 'ok' && <Pill tone={state.tone}>{state.label}</Pill>}
          <StepUpBadge validUntil={apply.validUntil} />
          <Button
            icon="sync"
            disabled={disabled}
            onClick={() => {
              setLatest('check')
              void check.start(checkBaseline)
            }}
          >
            {check.busy ? 'Checking…' : 'Check baseline'}
          </Button>
          <Button
            kind={attention.length > 0 && usable ? 'mint' : 'secondary'}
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
        <p className="px-4 py-5 text-[13px] text-muted lg:px-5">
          No baseline is set up. Start nodekeep-agent with <code className="font-mono text-ink">--baseline-dir</code> to compare this host with an Ansible
          playbook. The installation guide explains how.
        </p>
      )}
      {configured && (
        <>
          {baseline.runner.message && <Message>{baseline.runner.message}</Message>}
          {controls.length === 0 && <Empty>The playbook has no controls.</Empty>}
          {attention.length > 0 && (
            <ul aria-label="Controls that need attention" className="border-b border-line/70">
              {attention.map((control) => (
                <ControlRow key={control.id} control={control} />
              ))}
            </ul>
          )}
          {passing.length > 0 && (
            <Disclosure plain title="Passing controls" summary={[`${passing.length}/${controls.length} passed`, ...counted].join(' · ')}>
              <ul aria-label="Passing controls">
                {passing.map((control) => (
                  <ControlRow key={control.id} control={control} />
                ))}
              </ul>
            </Disclosure>
          )}
          <p className="border-t border-line/70 px-4 py-3 text-[12.5px] text-faint lg:px-5">
            <span className="font-mono text-muted">{baseline.playbook}</span> · checked <When at={baseline.last_checked_at} /> · applied{' '}
            <When at={baseline.last_applied_at} />. {usable && 'A check changes nothing. Applying the playbook can restart SSH, Docker, and therefore containers.'}
          </p>
        </>
      )}
      {apply.request && <StepUpModal key={apply.request.id} request={apply.request} />}
    </Card>
  )
}
