import { Link, useNavigate, useSearch } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import { type HardeningRule, HardeningState, type ListHardeningResponse } from '../gen/nodekeep/v1/hardening_pb'
import { Actions, Button, ChangeButton, Filters } from '../ui/action'
import { CheckBox, SearchField, TextField } from '../ui/form'
import { count, when } from '../ui/format'
import { Difference, Empty, Lines, Load, Meter, Section, Status } from '../ui/parts'
import type { Tone } from '../ui/tone'
import { usePropose } from '../ui/propose'
import { canFix, groupsOf, type HardeningFilter, isOpen, rulesIn, stateFilters } from './hardening-filter'
import { RestartNote } from './restart-note'
import { SecurityFrame } from './security'
import { nothing } from './security-filter'
import { useHardening } from './vulnerabilities'

const states: Record<HardeningState, { tone: Tone; text: string }> = {
  [HardeningState.UNSPECIFIED]: { tone: 'muted', text: 'Unknown' },
  [HardeningState.FULFILLED]: { tone: 'good', text: 'Holds' },
  [HardeningState.OPEN]: { tone: 'high', text: 'Open' },
  [HardeningState.ACCEPTED]: { tone: 'muted', text: 'Accepted' },
  [HardeningState.RESTART]: { tone: 'medium', text: 'After a restart' },
}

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
  const filter = useSearch({ from: '/security/hardening' })
  const navigate = useNavigate()
  const [chosen, setChosen] = useState<string[]>([])
  const found = rulesIn(data.rules, filter)
  const shown = found.filter((stateFilters.find(({ state }) => state === filter.state) ?? stateFilters[0]).matches)
  const fixable = shown.filter(canFix)
  // A fix or a filter can take one away while it is chosen.
  const selected = shown.filter((rule) => isOpen(rule) && chosen.includes(rule.id))
  const change = (changed: HardeningFilter) => void navigate({ to: '.', search: { ...filter, ...changed }, replace: true, resetScroll: false })
  const choose = (rules: HardeningRule[], checked: boolean) => {
    const ids = idsOf(rules)
    const others = chosen.filter((id) => !ids.includes(id))
    setChosen(checked ? [...others, ...ids] : others)
  }
  return (
    <>
      <RestartNote />
      <Groups rules={data.rules} filter={filter} />
      <div role="search" aria-label="Filter" className="flex flex-wrap items-center gap-2">
        <Filters
          filters={stateFilters.map(({ title, matches }) => `${title} ${found.filter(matches).length}`)}
          chosen={stateFilters.findIndex(({ state }) => state === filter.state)}
          onChoose={(index) => change({ state: stateFilters[index]?.state })}
        />
        <div className="min-w-56 flex-1 max-md:w-full max-md:flex-none">
          <SearchField title="Rule or setting" value={filter.text ?? ''} onChange={(text) => change({ text: text || undefined })} />
        </div>
      </div>
      {selected.length > 0 ? <Selected rules={selected} /> : fixable.length > 1 && <Fixable rules={fixable} />}
      {shown.length === 0 && <Empty>{filter.group || filter.text ? nothing : filter.state ? 'There is none.' : 'Nothing is open.'}</Empty>}
      {groupsOf(shown).map(({ title, rules }) => {
        const open = rules.filter(isOpen)
        const ticked = open.filter((rule) => selected.includes(rule)).length
        return (
          <Section
            key={title}
            title={title}
            choice={
              open.length > 0 && (
                <span className="flex pl-4">
                  <CheckBox label={`Choose all of ${title}`} checked={ticked === open.length} some={ticked > 0 && ticked < open.length} onChange={(checked) => choose(open, checked)} />
                </span>
              )
            }
          >
            <Lines>
              {rules.map((rule) => (
                <Rule
                  key={rule.id}
                  rule={rule}
                  withState={filter.state === 'all'}
                  choice={
                    open.length > 0 && (
                      <span className="flex w-4 max-md:w-5">
                        {isOpen(rule) && <CheckBox label={`Choose ${rule.title}`} checked={selected.includes(rule)} onChange={(checked) => choose([rule], checked)} />}
                      </span>
                    )
                  }
                />
              ))}
            </Lines>
          </Section>
        )
      })}
    </>
  )
}

/** How many rules hold in each group. A click shows only that group. */
function Groups({ rules, filter }: { rules: HardeningRule[]; filter: HardeningFilter }) {
  return (
    <nav aria-label="Groups" className="card grid grid-cols-2 md:grid-cols-4">
      {[{ title: undefined, rules }, ...groupsOf(rules)].map(({ title, rules }) => {
        const holding = rules.filter((rule) => rule.state === HardeningState.FULFILLED).length
        // The filter below says how many of all are open.
        const open = title ? rules.filter(isOpen).length : 0
        return (
          <Link
            key={title ?? ''}
            to="/security/hardening"
            search={{ ...filter, group: title }}
            replace
            resetScroll={false}
            activeOptions={{ exact: true }}
            activeProps={{ className: 'bg-raised [&>span:first-child]:text-primary' }}
            className="border-line hover:bg-raised -mr-px -mb-px flex flex-col gap-1.5 border-r border-b px-4 py-2.5"
          >
            <span className="text-muted text-xs">{title ?? 'All rules'}</span>
            <span className="flex flex-wrap items-baseline gap-x-2">
              <span className="font-sans text-base font-semibold">
                {holding} of {rules.length} hold
              </span>
              {open > 0 && <span className="text-high text-xs">{open} open</span>}
            </span>
            <Meter share label={`Rules that hold: ${title ?? 'all'}`} value={holding / rules.length} />
          </Link>
        )
      })}
    </nav>
  )
}

const idsOf = (rules: HardeningRule[]) => rules.map((rule) => rule.id)

function Fixable({ rules }: { rules: HardeningRule[] }) {
  return (
    <div className="flex flex-wrap items-center gap-x-5 gap-y-2 px-4">
      <p className="text-muted min-w-0 flex-1 font-sans">Nodekeep can fix {count(rules.length, 'rule')}.</p>
      <ChangeButton word="Fix all" subject="rules that are shown" change={{ case: 'fixHardening', value: { ruleIds: idsOf(rules) } }} />
    </div>
  )
}

/** What can be done with all rules that somebody has chosen. */
function Selected({ rules }: { rules: HardeningRule[] }) {
  const [asking, setAsking] = useState(false)
  const fixable = rules.filter(canFix)
  return (
    <div className="border-primary bg-surface sticky top-3 z-10 flex flex-col gap-3 rounded-[10px] border px-4 py-2.5">
      <div className="flex flex-wrap items-center gap-2">
        <p className="flex-1 font-sans max-md:basis-full">
          {rules.length} chosen{fixable.length < rules.length && (fixable.length > 0 ? `. Nodekeep can fix ${fixable.length} of them.` : '. Nodekeep cannot fix that.')}
        </p>
        <Button word="Accept selected" pressed={asking} onClick={() => setAsking(!asking)} />
        {fixable.length > 0 && <ChangeButton word="Fix selected" subject="rules" change={{ case: 'fixHardening', value: { ruleIds: idsOf(fixable) } }} />}
      </div>
      {asking && <Reason rules={rules} />}
    </div>
  )
}

function Rule({ rule, withState, choice }: { rule: HardeningRule; withState: boolean; choice: ReactNode }) {
  const [asking, setAsking] = useState(false)
  const [preview, setPreview] = useState(false)
  const { tone, text } = states[rule.state]
  const open = isOpen(rule)
  return (
    <div className="flex flex-col gap-3 px-4 py-2.5">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        {choice}
        <div className="min-w-0 flex-1 basis-60">
          <h3 className="text-[13px] font-semibold">{rule.title}</h3>
          <p className="text-muted font-sans">{rule.state === HardeningState.ACCEPTED ? rule.reason : rule.why}</p>
        </div>
        {open && (
          <div className="min-w-0 flex-1 basis-60 empty:hidden max-md:basis-full max-md:pl-9">
            {rule.problems.map((problem) => <p key={problem} className="text-medium font-sans wrap-anywhere">{problem}</p>)}
            {rule.effects.length > 0 && <p className="font-sans">{rule.effects.join(' ')}</p>}
            {rule.lines.length > 0 && (
              <details onToggle={(event) => setPreview(event.currentTarget.open)}>
                <summary className="text-muted hover:text-ink max-md:py-2">What changes</summary>
                {preview && (
                  <div className="pt-2">
                    <Difference lines={rule.lines} />
                  </div>
                )}
              </details>
            )}
          </div>
        )}
        {withState && (
          <div className="w-32">
            <Status tone={tone}>{text}</Status>
          </div>
        )}
        <div className="flex min-w-36 justify-end max-md:justify-start">
          <Actions>
            {canFix(rule) && <ChangeButton quiet word="Fix" subject={rule.title} change={{ case: 'fixHardening', value: { ruleIds: [rule.id] } }} />}
            {open && <Button word="Accept" label={`Accept ${rule.title}`} pressed={asking} onClick={() => setAsking(!asking)} />}
            {rule.state === HardeningState.ACCEPTED && (
              <ChangeButton word="End" subject={`the acceptance of ${rule.title}`} change={{ case: 'acceptHardening', value: { ruleIds: [rule.id], accepted: false } }} />
            )}
          </Actions>
        </div>
      </div>
      {asking && <Reason rules={[rule]} />}
    </div>
  )
}

/** Asks why rules may stay open. */
function Reason({ rules }: { rules: HardeningRule[] }) {
  const [reason, setReason] = useState('')
  const propose = usePropose()
  return (
    <form
      className="flex flex-wrap items-end gap-3"
      onSubmit={(event) => {
        event.preventDefault()
        propose.mutate({ case: 'acceptHardening', value: { ruleIds: idsOf(rules), accepted: true, reason } })
      }}
    >
      <div className="min-w-0 flex-1 basis-60">
        <TextField title="Reason" required value={reason} onChange={setReason} placeholder={rules.length > 1 ? 'Why they can stay open' : 'Why it can stay open'} />
      </div>
      <Button submit word="Accept" disabled={propose.isPending} />
    </form>
  )
}
