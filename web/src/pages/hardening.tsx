import { useSearch } from '@tanstack/react-router'
import { type ReactNode, useId, useState } from 'react'
import { type HardeningRule, HardeningState, type ListHardeningResponse } from '../gen/nodekeep/v1/hardening_pb'
import { Button, ChangeButton, Filters, Fold } from '../ui/action'
import { CheckBox, SearchField, TextField } from '../ui/form'
import { count, when } from '../ui/format'
import { Difference, Empty, Load, Status } from '../ui/parts'
import type { Tone } from '../ui/tone'
import { usePropose } from '../ui/propose'
import { useShow } from '../ui/way-back'
import { canFix, effectsOf, foldGroup, foldRule, groupsOf, type HardeningFilter, holding, isOpen, isSearch, isUnfolded, rulesIn, stateFilters } from './hardening-filter'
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
  [HardeningState.IMPOSSIBLE]: { tone: 'muted', text: 'Not possible here' },
}

export function HardeningPage() {
  const hardening = useHardening()
  const { data } = hardening
  return (
    <SecurityFrame
      text={data && (data.checkTime ? `Checked ${when(data.checkTime)}. ${shareOf(data.rules)} They follow the CIS Benchmark for Debian 13, Level 1 Server.` : 'Nobody has compared the node with the rules yet.')}
      actions={<ChangeButton word="Check" subject="the hardening" change={{ case: 'checkHardening', value: {} }} />}
    >
      <Load from={hardening}>{(data) => (data.checkTime ? <Rules data={data} /> : <Empty>Start a check to see how well this node is protected.</Empty>)}</Load>
    </SecurityFrame>
  )
}

function shareOf(rules: HardeningRule[]) {
  const { hold, of } = holding(rules)
  return `${hold} of ${of} rules hold.`
}

function Rules({ data }: { data: ListHardeningResponse }) {
  const filter = useSearch({ from: '/security/hardening' })
  const [chosen, setChosen] = useState<string[]>([])
  const found = rulesIn(data.rules, filter)
  // There is no button for a state that no rule has.
  const filters = stateFilters.filter(({ state, matches }) => !state || state === filter.state || data.rules.some(matches))
  const shown = found.filter((stateFilters.find(({ state }) => state === filter.state) ?? stateFilters[0]).matches)
  const fixable = shown.filter(canFix)
  // A fix or a filter can take one away while it is chosen.
  const selected = shown.filter((rule) => isOpen(rule) && chosen.includes(rule.id))
  const change = useShow<HardeningFilter>()
  const choose = (rules: HardeningRule[], checked: boolean) => {
    const ids = idsOf(rules)
    const others = chosen.filter((id) => !ids.includes(id))
    setChosen(checked ? [...others, ...ids] : others)
  }
  const choice = (label: string, rules: HardeningRule[]) => shown.some(isOpen) && <Choose label={label} rules={rules} chosen={selected} onChoose={choose} />
  const search = (changed: HardeningFilter) => change({ ...changed, closed: undefined })
  const searching = isSearch(filter)
  const groups = groupsOf(data.rules)
    .map(({ title, rules }) => ({ title, all: rules, rules: rules.filter((rule) => shown.includes(rule)) }))
    .filter(({ rules }) => !searching || rules.length > 0)
  return (
    <>
      <RestartNote />
      <div role="search" aria-label="Filter" className="flex flex-wrap items-center gap-2">
        <Filters
          filters={filters.map(({ title, matches }) => `${title} ${found.filter(matches).length}`)}
          chosen={filters.findIndex(({ state }) => state === filter.state)}
          onChoose={(index) => search({ state: filters[index]?.state })}
        />
        <div className="min-w-56 flex-1 max-md:w-full max-md:flex-none">
          <SearchField title="Rule or setting" value={filter.text ?? ''} onChange={(text) => search({ text: text || undefined })} />
        </div>
      </div>
      {selected.length > 0 ? <Selected rules={selected} /> : fixable.length > 1 && <Fixable rules={fixable} />}
      {groups.length === 0 ? (
        <Empty>{filter.text ? nothing : 'There is none.'}</Empty>
      ) : (
        <ul aria-label="Groups" className="card [&>*+*]:border-line [&>*+*]:border-t">
          {groups.map(({ title, all, rules }) => (
            <Group
              key={title}
              title={title}
              numbers={searching ? <span className="text-muted">{count(rules.length, 'rule')}</span> : <Numbers rules={all} />}
              choice={choice(`Choose all of ${title}`, rules)}
              open={rules.length > 0 && isUnfolded(filter, title)}
              onToggle={rules.length > 0 ? () => change(foldGroup(filter, title)) : undefined}
            >
              {rules.map((rule) => (
                <Rule
                  key={rule.id}
                  rule={rule}
                  choice={choice(`Choose ${rule.title}`, [rule])}
                  withState={filter.state === 'all'}
                  open={filter.open?.includes(rule.id)}
                  onToggle={isOpen(rule) ? () => change(foldRule(filter, rule.id)) : undefined}
                />
              ))}
            </Group>
          ))}
        </ul>
      )}
    </>
  )
}

/** How many rules of a group hold, and how many are open. */
function Numbers({ rules }: { rules: HardeningRule[] }) {
  const { hold, of } = holding(rules)
  const open = rules.filter(isOpen).length
  return (
    <>
      <span className="text-muted md:w-32">{of > 0 ? `${hold} of ${of} hold` : 'Not possible here'}</span>
      <span className="text-high md:w-16 md:text-right">{open > 0 && `${open} open`}</span>
    </>
  )
}

interface ChooseProps {
  label: string
  rules: HardeningRule[]
  chosen: HardeningRule[]
  onChoose: (rules: HardeningRule[], checked: boolean) => void
}

/** Chooses those of some rules that are open. If none is, it only leaves the space for a checkbox. */
function Choose({ label, rules, chosen, onChoose }: ChooseProps) {
  const open = rules.filter(isOpen)
  const ticked = open.filter((rule) => chosen.includes(rule)).length
  return (
    <span className="flex w-4 flex-none max-md:w-5">
      {open.length > 0 && <CheckBox label={label} checked={ticked === open.length} some={ticked > 0 && ticked < open.length} onChange={(checked) => onChoose(open, checked)} />}
    </span>
  )
}

interface RowProps {
  choice: ReactNode
  open?: boolean
  /** Not there if there is nothing to unfold. */
  onToggle?: () => void
}

/** What unfolds something, or looks the same without an arrow. */
function Face({ open = false, controls, onToggle, children }: Omit<RowProps, 'choice'> & { controls: string; children: ReactNode }) {
  if (!onToggle) return <span className="flex min-h-11 min-w-0 flex-1 items-center pl-7">{children}</span>
  return (
    <Fold open={open} controls={controls} onToggle={onToggle}>
      {children}
    </Fold>
  )
}

function Group({ title, numbers, choice, open, onToggle, children }: RowProps & { title: string; numbers: ReactNode; children: ReactNode }) {
  const list = useId()
  return (
    <li>
      <div className="flex min-h-14 items-center gap-4 px-4">
        {choice}
        <h2 className="flex min-w-0 flex-1">
          <Face open={open} controls={list} onToggle={onToggle}>
            <span className="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-4 font-mono text-[13px] font-normal">
              <span className="flex-1 font-sans text-sm font-semibold max-md:basis-full">{title}</span>
              {numbers}
            </span>
          </Face>
        </h2>
      </div>
      {open && (
        <ul id={list} aria-label={title} className="bg-side border-line [&>*+*]:border-line border-t [&>*+*]:border-t">
          {children}
        </ul>
      )}
    </li>
  )
}

const idsOf = (rules: HardeningRule[]) => rules.map((rule) => rule.id)

function Fixable({ rules }: { rules: HardeningRule[] }) {
  return (
    <div className="flex flex-col gap-2 px-4">
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
        <p className="text-muted min-w-0 flex-1 font-sans">Nodekeep can fix {count(rules.length, 'rule')}.</p>
        <ChangeButton word="Fix all" subject="rules that Nodekeep can fix" change={{ case: 'fixHardening', value: { ruleIds: idsOf(rules) } }} />
      </div>
      <Effects rules={rules} />
    </div>
  )
}

/** What the user has to know before the fix of several rules, also of those that are folded. The number tells how many there are, because the list scrolls. */
function Effects({ rules }: { rules: HardeningRule[] }) {
  const title = useId()
  const effects = effectsOf(rules)
  if (effects.length === 0) return null
  return (
    <div className="flex flex-col gap-1.5 font-sans">
      <p id={title} className="text-muted">
        {count(effects.length, 'thing')} to know before a fix
      </p>
      <ul aria-labelledby={title} tabIndex={0} className="border-line flex max-h-32 flex-col gap-1 overflow-y-auto border-l pl-3">
        {effects.map(([effect, titles]) => (
          <li key={effect}>
            {effect} <span className="text-muted">{titles.length > 1 ? count(titles.length, 'rule') : titles[0]}</span>
          </li>
        ))}
      </ul>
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
      <Effects rules={fixable} />
      {asking && <Reason rules={rules} />}
    </div>
  )
}

function Rule({ rule, choice, withState, open, onToggle }: RowProps & { rule: HardeningRule; withState: boolean }) {
  const details = useId()
  const { tone, text } = states[rule.state]
  const accepted = rule.state === HardeningState.ACCEPTED
  return (
    <li className="px-4 py-1">
      <div className="flex items-center gap-4">
        {choice}
        <Face open={open} controls={details} onToggle={onToggle}>
          <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-4 py-1">
            <span className="min-w-0 flex-[1_1_210px] font-sans">
              <span className="block font-semibold">{rule.title}</span>
              <span className="text-muted block">{textOf(rule)}</span>
            </span>
            {withState ? (
              <span className="md:w-40">
                <Status tone={tone}>{text}</Status>
              </span>
            ) : (
              isOpen(rule) && !rule.canFix && <span className="text-muted text-xs">By hand</span>
            )}
          </span>
        </Face>
        {(withState || accepted) && (
          <span className="flex justify-end md:w-14 max-md:empty:hidden">
            {accepted && <ChangeButton word="End" subject={`the acceptance of ${rule.title}`} change={{ case: 'acceptHardening', value: { ruleIds: [rule.id], accepted: false } }} />}
          </span>
        )}
      </div>
      {isOpen(rule) && open && <Details id={details} rule={rule} />}
    </li>
  )
}

function textOf({ state, reason, problems, why }: HardeningRule) {
  if (state === HardeningState.ACCEPTED) return reason
  return state === HardeningState.IMPOSSIBLE ? problems.join(' ') : why
}

/** What a rule needs, and what can be done with it. */
function Details({ id, rule }: { id: string; rule: HardeningRule }) {
  const [asking, setAsking] = useState(false)
  return (
    <div id={id} className="flex flex-col gap-3 pt-1 pb-3 pl-9 md:pl-15">
      {rule.problems.map((problem) => (
        <p key={problem} className="text-medium font-sans wrap-anywhere">
          {problem}
        </p>
      ))}
      {rule.effects.length > 0 && <p className="font-sans">{rule.effects.join(' ')}</p>}
      {rule.lines.length > 0 && <Difference lines={rule.lines} />}
      <div className="flex gap-2">
        {rule.canFix && <ChangeButton quiet word="Fix" subject={rule.title} change={{ case: 'fixHardening', value: { ruleIds: [rule.id] } }} />}
        <Button word="Accept" label={`Accept ${rule.title}`} pressed={asking} onClick={() => setAsking(!asking)} />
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
