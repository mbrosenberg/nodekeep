import { Link, Outlet, useSearch } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import { type HardeningRule, HardeningState, type ListHardeningResponse } from '../gen/nodekeep/v1/hardening_pb'
import { Actions, ButtonLink, ChangeButton, Filters, LinkButton, Slot } from '../ui/action'
import { SearchField } from '../ui/form'
import { count, nearDay, when } from '../ui/format'
import type { MarkKind } from '../ui/mark'
import { Difference, Empty, Facts, Load, Status } from '../ui/parts'
import { Scale } from '../ui/scale'
import { Strip } from '../ui/strip'
import { type Column, type Group, Table } from '../ui/table'
import { FilterRow } from '../ui/table-parts'
import { useShow } from '../ui/way-back'
import { canFix, changeOf, effectsOf, foldGroup, groupsOf, type HardeningFilter, holding, isGrouped, isOpen, isSearch, isUnfolded, rulesIn, stateFilters } from './hardening-filter'
import { RestartNode, RestartNote } from './restart-note'
import { SecurityFrame } from './security'
import { nothing } from './security-filter'
import { useHardening } from './vulnerabilities'

const states: Record<HardeningState, { mark: MarkKind; text: string }> = {
  [HardeningState.UNSPECIFIED]: { mark: 'none', text: 'Unknown' },
  [HardeningState.FULFILLED]: { mark: 'good', text: 'Holds' },
  [HardeningState.OPEN]: { mark: 'better', text: 'Open' },
  [HardeningState.ACCEPTED]: { mark: 'off', text: 'Accepted' },
  [HardeningState.RESTART]: { mark: 'waits', text: 'After a restart' },
  [HardeningState.IMPOSSIBLE]: { mark: 'none', text: 'Not possible here' },
}

const check = { case: 'checkHardening', value: {} } as const

export function HardeningPage() {
  const hardening = useHardening()
  const { data } = hardening
  const fixable = data?.rules.filter(canFix) ?? []
  return (
    <SecurityFrame
      tab="Hardening"
      text={data?.checkTime && `Checked ${when(data.checkTime)}. ${shareOf(data.rules)} They follow the CIS Benchmark for Debian 13, Level 1 Server.`}
      actions={
        data?.checkTime && (
          <>
            <ChangeButton word="Check" subject="the hardening" change={check} />
            {fixable.length > 0 && (
              <span data-takes className="contents">
                <ChangeButton word="Fix all" subject="rules that Nodekeep can fix" change={{ case: 'fixHardening', value: { ruleIds: idsOf(fixable) } }} />
              </span>
            )}
          </>
        )
      }
    >
      <Load from={hardening}>
        {(data) => (data.checkTime ? <Rules data={data} /> : <Empty action={<ChangeButton word="Check" subject="the hardening" kind="filled" change={check} />}>Nobody has compared the node with the rules yet. A check changes nothing.</Empty>)}
      </Load>
      <Outlet />
    </SecurityFrame>
  )
}

function shareOf(rules: HardeningRule[]) {
  const { hold, of } = holding(rules)
  return `${hold} of ${of} rules hold.`
}

const idsOf = (rules: HardeningRule[]) => rules.map((rule) => rule.id)

function Rules({ data }: { data: ListHardeningResponse }) {
  const filter = useSearch({ from: '/security/hardening' })
  const [chosen, setChosen] = useState<string[]>([])
  const found = rulesIn(data.rules, filter)
  // There is no button for a state that no rule has.
  const filters = stateFilters.filter(({ state, matches }) => !state || state === 'all' || state === filter.state || data.rules.some(matches))
  const chosenFilter = filters.findIndex(({ state }) => state === filter.state)
  const shown = found.filter(filters[chosenFilter]?.matches ?? isOpen)
  // A fix or a filter can take one away while it is chosen.
  const selected = shown.filter((rule) => isOpen(rule) && chosen.includes(rule.id))
  const fixable = selected.filter(canFix)
  const change = useShow<HardeningFilter & { open: string }>()
  const search = (changed: HardeningFilter) => change({ ...changed, closed: undefined })
  const grouped = isGrouped(filter)
  const groups = groupsOf(data.rules).map(({ title, rules }): Group<HardeningRule> => ({
    key: title,
    title,
    facts: factsOf(rules),
    rows: rules.filter((rule) => shown.includes(rule)),
    folded: !isUnfolded(filter, title),
  }))
  return (
    <>
      <RestartNote />
      <Plate rules={data.rules} selected={selected} />
      <FilterRow
        chosen={{
          count: selected.length,
          onClear: () => setChosen([]),
          actions: (
            <>
              {fixable.length > 0 && <ChangeButton word={`Fix ${fixable.length} ${fixable.length === 1 ? 'rule' : 'rules'}`} subject="of your choice" change={{ case: 'fixHardening', value: { ruleIds: idsOf(fixable) } }} />}
              <AcceptLink label="Accept the chosen rules" rules={selected} />
            </>
          ),
        }}
      >
        {selected.length === 0 && (
          <>
            <SearchField title="Rule or setting" value={filter.text ?? ''} onChange={(text) => search({ text: text || undefined })} />
            <Filters label="State" filters={filters.map(({ title, matches }) => ({ title, count: found.filter(matches).length }))} chosen={chosenFilter} onChoose={(index) => search({ state: filters[index]?.state })} />
          </>
        )}
      </FilterRow>
      <Table
        label="Rules"
        compact
        {...(grouped ? { groups: groups.filter(({ rows }) => rows.length > 0), onFold: (title: string) => change(foldGroup(filter, title)) } : { rows: shown })}
        rowKey={({ id }) => id}
        empty={isSearch(filter) ? nothing : filter.state ? 'There is none.' : 'No rule is open.'}
        columns={columns(grouped)}
        choice={shown.some(isOpen) ? { chosen: idsOf(selected), onChoose: setChosen, label: ({ title }) => title, can: isOpen } : undefined}
        detail={{ of: (rule) => <Details rule={rule} />, label: ({ title }) => title }}
      />
    </>
  )
}

const Strong = ({ children }: { children: ReactNode }) => <strong className="text-bone-1 font-semibold">{children}</strong>

/** How many rules hold, and how many more could. */
function Plate({ rules, selected }: { rules: HardeningRule[]; selected: HardeningRule[] }) {
  const [knows, setKnows] = useState(false)
  const { hold, of } = holding(rules)
  const numberOf = (state: HardeningState) => rules.filter((rule) => rule.state === state).length
  const [open, accepted, waiting, impossible] = [HardeningState.OPEN, HardeningState.ACCEPTED, HardeningState.RESTART, HardeningState.IMPOSSIBLE].map(numberOf)
  const all = rules.filter(canFix)
  const byHand = (open ?? 0) - all.length
  // What somebody is about to fix matters more than the rest.
  const effects = effectsOf(selected.some(canFix) ? selected.filter(canFix) : all)
  const isOne = (number?: number) => number === 1
  return (
    <div>
      <section aria-label="Rules that hold" className="plate @container px-4 pt-6 md:px-8 md:pt-8">
        <div className="flex flex-col gap-y-4 @min-[720px]:flex-row">
          <p className="w-49 flex-none">
            <span className="type-small text-bone-3 block">Rules that hold</span>
            <span className="type-figure-medium mt-5 inline-block">{hold}</span> <span className="type-small text-bone-3 ml-1">of {of}</span>
          </p>
          <div className="mt-auto min-w-0 flex-1">
            <Scale
              small
              label={`${hold} of ${of} rules hold. Nodekeep can fix ${all.length}. ${byHand} need your hand.`}
              total={Math.max(of, 1)}
              segments={[
                { size: hold, text: `${hold} hold`, bg: 'bg-ash' },
                { title: 'Fix all', size: all.length, text: `+${all.length}`, bg: 'bg-bone-1', takes: true },
                { title: 'By hand', size: byHand, text: String(byHand), bg: 'bg-bone-1' },
              ]}
            />
          </div>
        </div>
        <Strip
          facts={[
            <>
              <Strong>{open === 0 ? 'None' : open}</Strong> {isOne(open) || open === 0 ? 'is' : 'are'} open
            </>,
            all.length > 0 && (
              <>
                Nodekeep can fix <Strong>{all.length}</Strong>
              </>
            ),
            Boolean(accepted || waiting) && (
              <>
                {accepted ? (
                  <>
                    <Strong>{accepted}</Strong> {isOne(accepted) ? 'is' : 'are'} accepted{waiting ? ', ' : ''}
                  </>
                ) : null}
                {waiting ? (
                  <>
                    <Strong>{waiting}</Strong> {isOne(waiting) ? 'holds' : 'hold'} after a restart
                  </>
                ) : null}
              </>
            ),
            Boolean(impossible) && (
              <>
                <Strong>{impossible}</Strong> {isOne(impossible) ? 'is' : 'are'} not possible here and {isOne(impossible) ? 'does' : 'do'} not count
              </>
            ),
          ]}
          note={
            effects.length > 0 && (
              <LinkButton aria-expanded={knows} onClick={() => setKnows(!knows)}>
                {count(effects.length, 'thing')} to know before a fix
              </LinkButton>
            )
          }
        />
      </section>
      {knows && effects.length > 0 && (
        <ul aria-label="To know before a fix" className="grid gap-x-10 gap-y-4 px-4 pt-4 sm:grid-cols-2 md:px-8 lg:grid-cols-3">
          {effects.map(({ effect, groups }) => (
            <li key={effect}>
              <span className="type-small text-bone-3 block">{groups.join(', ')}</span>
              {effect}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

/** What the line of a group says below the heads of the columns. */
function factsOf(rules: HardeningRule[]): Record<string, ReactNode> {
  const { hold, of } = holding(rules)
  const numberOf = (state: HardeningState) => rules.filter((rule) => rule.state === state).length
  const open = numberOf(HardeningState.OPEN)
  const others = ([[HardeningState.ACCEPTED, 'accepted'], [HardeningState.RESTART, 'after a restart'], [HardeningState.IMPOSSIBLE, 'not possible here']] as const).flatMap(([state, text]) => (numberOf(state) > 0 ? [`${numberOf(state)} ${text}`] : []))
  return {
    State: of > 0 ? `${hold} of ${of} hold` : 'None can hold here',
    Note: (open > 0 || others.length > 0) && (
      <span className="flex gap-x-5">
        {open > 0 && <Status mark="better">{open} open</Status>}
        {others.join(', ')}
      </span>
    ),
  }
}

const columns = (grouped: boolean): Column<HardeningRule>[] => [
  {
    title: 'Rule',
    width: 515,
    cell: (rule) => (
      <>
        <span className={grouped ? '' : 'type-name'}>
          <span className={isDone(rule) ? 'text-bone-3' : 'font-medium'}>{rule.title}</span>
        </span>
        {!grouped && <span className="second-line">{rule.group}</span>}
      </>
    ),
  },
  { title: 'State', stack: 'side', width: 168, cell: ({ state }) => <Status mark={states[state].mark}>{states[state].text}</Status> },
  { title: 'Note', rank: 2, stack: 'line', width: 336, cell: (rule) => <span className="text-bone-2">{noteOf(rule)}</span> },
  {
    title: '',
    width: 101,
    cell: (rule) => (
      <Actions>
        <RuleAction rule={rule} />
      </Actions>
    ),
  },
]

/** Whether there is nothing to do about a rule. */
const isDone = ({ state }: HardeningRule) => state === HardeningState.FULFILLED || state === HardeningState.IMPOSSIBLE

/** The most important thing to know about a rule, in a few words. */
function noteOf({ state, canFix, effects, reason, problems, untilTime }: HardeningRule) {
  switch (state) {
    case HardeningState.OPEN:
      return canFix ? effects[0] : 'By hand'
    case HardeningState.ACCEPTED:
      return [reason.replace(/\.$/, ''), untilTime && `Until ${nearDay(untilTime)}`].filter(Boolean).join('. ')
    case HardeningState.IMPOSSIBLE:
      return problems.join(' ')
  }
}

/** The one thing to do about a rule. */
function RuleAction({ rule }: { rule: HardeningRule }) {
  switch (rule.state) {
    case HardeningState.OPEN:
      return rule.canFix ? <ChangeButton word="Fix" subject={rule.title} change={{ case: 'fixHardening', value: { ruleIds: [rule.id] } }} /> : <AcceptLink label={`Accept ${rule.title}`} rules={[rule]} />
    case HardeningState.ACCEPTED:
      return <ChangeButton word="End" subject={`the acceptance of ${rule.title}`} change={{ case: 'acceptHardening', value: { ruleIds: [rule.id], accepted: false } }} />
    case HardeningState.RESTART:
      return <RestartNode />
  }
}

/** Opens the panel that asks for a reason. What the page shows stays. */
function AcceptLink({ label, rules }: { label: string; rules: HardeningRule[] }) {
  const shown = useSearch({ from: '/security/hardening' })
  return <ButtonLink word="Accept" label={label} to="/security/hardening/accept" search={{ ...shown, rules: idsOf(rules) }} resetScroll={false} />
}

/** What a rule is good for, what it needs, and what else can be done with it. */
function Details({ rule }: { rule: HardeningRule }) {
  const { state, why, problems, effects, lines, reason, untilTime, terminal } = rule
  const change = changeOf(lines)
  const facts: [string, ReactNode][] = []
  const listed = (texts: string[]) => texts.map((text) => <span key={text} className="block">{text}</span>)
  const code = (text: string) => <span className="type-mono wrap-anywhere">{text}</span>
  if (change) {
    facts.push(['Now', change.before ? code(change.before) : 'Not set there'], ['With the fix', change.after ? code(change.after) : 'Not set there any more'])
    if (change.place) facts.push(['Where', code(change.place)])
  }
  if (reason) facts.push(['Reason', `${reason}${untilTime ? ` Until ${when(untilTime)}.` : ''}`])
  if (problems.length > 0) facts.push([state === HardeningState.IMPOSSIBLE ? 'Why not' : rule.canFix ? 'Look at' : 'By hand', listed(problems)])
  if (effects.length > 0) facts.push(['To know', listed(effects)])
  if (canFix(rule)) {
    facts.push([
      'Way back',
      <>
        Undo in{' '}
        <Link to="/history" className="link">
          History
        </Link>{' '}
        brings back how it was.
      </>,
    ])
  }
  return (
    <div className="flex flex-col gap-4 pt-4 [--label:140px]">
      <p className="type-sentence text-bone-2 max-w-[72ch]">{why}.</p>
      {facts.length > 0 && <Facts facts={facts} />}
      {!change && lines.length > 0 && <Difference lines={lines} />}
      {(canFix(rule) || (isOpen(rule) && terminal)) && (
        <Slot className="-ml-2 flex flex-wrap items-center gap-2">
          {canFix(rule) && <AcceptLink label={`Accept ${rule.title}`} rules={[rule]} />}
          {terminal && <ButtonLink word="Open terminal" kind="plain" to="/nodes/terminal" />}
        </Slot>
      )}
    </div>
  )
}
