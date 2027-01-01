import type { HardeningRule, ListHardeningResponse } from '../gen/nodekeep/v1/hardening_pb'
import { ButtonLink, ChangeButton } from '../ui/action'
import { LedgerLine } from '../ui/ledger'
import { Strong } from '../ui/strip'
import { canFix, holding, isOpen } from './hardening-filter'

const line = { title: 'Hardening', link: { to: '/security/hardening' } } as const

/** Says how well the node keeps the rules, in one line. */
export function HardeningLine({ hardening: { checkTime, rules } }: { hardening: ListHardeningResponse }) {
  if (!checkTime) {
    return (
      <LedgerLine {...line} mark="better" action={<ChangeButton word="Check" subject="the hardening" change={{ case: 'checkHardening', value: {} }} />}>
        Nobody has compared the node with the rules yet.
      </LedgerLine>
    )
  }
  const open = rules.filter(isOpen)
  const { hold, of } = holding(rules)
  if (open.length === 0) {
    return (
      <LedgerLine {...line} mark="good">
        {hold === of ? `All ${of} rules hold.` : `${hold} of ${of} rules hold, and none is open.`}
      </LedgerLine>
    )
  }
  return (
    <LedgerLine {...line} mark="better" action={<ButtonLink word="Show" label="Show the open rules" to="/security/hardening" />}>
      {hold} of {of} rules hold. <Strong>{open.length}</Strong> {open.length === 1 ? 'is' : 'are'} open{help(open)}.
    </LedgerLine>
  )
}

/** Says how many open rules Nodekeep can fix by itself. */
function help(open: HardeningRule[]) {
  const fixable = open.filter(canFix).length
  if (fixable === 0) return ''
  return `, and Nodekeep can fix ${open.length === 1 ? 'it' : `${fixable === open.length ? 'all' : fixable} of them`}`
}
