import { useState } from 'react'
import { type HardeningRule, HardeningState, type ListHardeningResponse } from '../gen/nodekeep/v1/hardening_pb'
import { Actions, Button, ChangeButton, Filters } from '../ui/action'
import { TextField } from '../ui/form'
import { when } from '../ui/format'
import { Empty, Lines, Load, Section, Status, type Tone } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { RestartNote } from './restart-note'
import { SecurityFrame } from './security'
import { useHardening } from './vulnerabilities'

const states: Record<HardeningState, { tone: Tone; text: string }> = {
  [HardeningState.UNSPECIFIED]: { tone: 'muted', text: 'Unknown' },
  [HardeningState.FULFILLED]: { tone: 'good', text: 'Holds' },
  [HardeningState.OPEN]: { tone: 'high', text: 'Open' },
  [HardeningState.ACCEPTED]: { tone: 'muted', text: 'Accepted' },
  [HardeningState.RESTART]: { tone: 'medium', text: 'After a restart' },
}

const filters: { title: string; matches: (rule: HardeningRule) => boolean }[] = [
  { title: 'Open', matches: (rule) => rule.state === HardeningState.OPEN },
  { title: 'After a restart', matches: (rule) => rule.state === HardeningState.RESTART },
  { title: 'Accepted', matches: (rule) => rule.state === HardeningState.ACCEPTED },
  { title: 'All', matches: () => true },
]

export function HardeningPage() {
  const hardening = useHardening()
  const { data } = hardening
  return (
    <SecurityFrame
      text={data && (data.checkTime ? `Checked ${when(data.checkTime)}. The rules follow the CIS Benchmark for Debian 13, Level 1 Server.` : 'Nobody has compared the node with the rules yet.')}
      actions={<ChangeButton word="Check" subject="the hardening" change={{ case: 'checkHardening', value: {} }} />}
    >
      <Load from={hardening}>{(data) => (data.checkTime ? <Rules data={data} /> : <Empty>Start a check to see how well this node is protected.</Empty>)}</Load>
    </SecurityFrame>
  )
}

function Rules({ data }: { data: ListHardeningResponse }) {
  const [filter, setFilter] = useState(0)
  const propose = usePropose()
  const shown = data.rules.filter(filters[filter]?.matches ?? (() => true))
  const fixable = data.rules.filter((rule) => rule.state === HardeningState.OPEN && rule.canFix)
  const groups = [...new Set(data.rules.map((rule) => rule.group))]
  return (
    <>
      <RestartNote rules={data.rules.filter((rule) => rule.state === HardeningState.RESTART).map((rule) => rule.title)} />
      <div className="flex flex-wrap items-center gap-2">
        <Filters filters={filters.map(({ title, matches }) => `${title} ${data.rules.filter(matches).length}`)} chosen={filter} onChoose={setFilter} />
        {fixable.length > 1 && <Button word="Fix all" className="ml-auto" disabled={propose.isPending} onClick={() => propose.mutate({ case: 'fixHardening', value: {} })} />}
      </div>
      {shown.length === 0 && <Empty>{filter === 0 ? 'Nothing is open.' : 'There is none.'}</Empty>}
      {groups.map((group) => {
        const rules = data.rules.filter((rule) => rule.group === group)
        const rows = shown.filter((rule) => rule.group === group)
        return (
          rows.length > 0 && (
            <Section key={group} title={group} note={`${rules.filter((rule) => rule.state === HardeningState.FULFILLED).length} of ${rules.length}`}>
              <Lines>
                {rows.map((rule) => (
                  <Rule key={rule.id} rule={rule} />
                ))}
              </Lines>
            </Section>
          )
        )
      })}
    </>
  )
}

function Rule({ rule }: { rule: HardeningRule }) {
  const [asking, setAsking] = useState(false)
  const { tone, text } = states[rule.state]
  return (
    <div className="flex flex-col gap-3 px-4 py-2.5">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <div className="min-w-0 flex-1 basis-60">
          <h3 className="text-[13px] font-semibold">{rule.title}</h3>
          <p className="text-muted font-sans">{rule.state === HardeningState.ACCEPTED ? rule.reason : rule.why}</p>
          {rule.state === HardeningState.OPEN && rule.problems.map((problem) => <p key={problem} className="text-medium font-sans wrap-anywhere">{problem}</p>)}
        </div>
        <div className="w-32">
          <Status tone={tone}>{text}</Status>
        </div>
        <div className="flex min-w-36 justify-end max-md:justify-start">
          <Actions>
            {rule.state === HardeningState.OPEN && rule.canFix && <ChangeButton quiet word="Fix" subject={rule.title} change={{ case: 'fixHardening', value: { ruleIds: [rule.id] } }} />}
            {rule.state === HardeningState.OPEN && <Button word="Accept" label={`Accept ${rule.title}`} pressed={asking} onClick={() => setAsking(!asking)} />}
            {rule.state === HardeningState.ACCEPTED && (
              <ChangeButton word="End" subject={`the acceptance of ${rule.title}`} change={{ case: 'acceptHardening', value: { ruleId: rule.id, accepted: false } }} />
            )}
          </Actions>
        </div>
      </div>
      {asking && <Reason rule={rule} />}
    </div>
  )
}

/** Asks why a rule may stay open. */
function Reason({ rule }: { rule: HardeningRule }) {
  const [reason, setReason] = useState('')
  const propose = usePropose()
  return (
    <form
      className="flex flex-wrap items-end gap-3"
      onSubmit={(event) => {
        event.preventDefault()
        propose.mutate({ case: 'acceptHardening', value: { ruleId: rule.id, accepted: true, reason } })
      }}
    >
      <div className="min-w-0 flex-1 basis-60">
        <TextField title="Reason" required value={reason} onChange={setReason} placeholder="Why it can stay open" />
      </div>
      <Button submit word="Continue" disabled={propose.isPending} />
    </form>
  )
}
