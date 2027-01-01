import { useSearch } from '@tanstack/react-router'
import type { ListVulnerabilitiesResponse } from '../gen/nodekeep/v1/security_pb'
import { useDraft } from '../ui/draft'
import { DateField, SelectField, TextField } from '../ui/form'
import { count, listOf } from '../ui/format'
import { PanelForm } from '../ui/panel-form'
import { useForm } from '../ui/propose'
import { inPlaces } from './accept-places'
import { dayAfter, endOf, mostDays } from './day-after'
import { indexOf } from './patches'
import { useSecurity } from './vulnerabilities'

/** Lets vulnerabilities leave the list for a while. */
export function AcceptVulnerabilities() {
  const { ids, targets } = useSearch({ from: '/security/cves/accept' })
  const { data } = useSecurity()
  return data && <AcceptForm ids={ids} chosen={targets} data={data} />
}

/** Stands for all places that the list has shown, if there are others too. */
const shown = 'shown'

/** Begins with the places that the list has shown for these vulnerabilities, because it can hide some. */
function AcceptForm({ ids, chosen, data }: { ids: string[]; chosen: string[]; data: ListVulnerabilitiesResponse }) {
  const { targets } = indexOf(data)
  const titleOf = (target: string) => targets.get(target)?.title ?? target
  const all = [...new Set(inPlaces(data.vulnerabilities, ids, () => true).flatMap((item) => item.targets))]
  const some = all.filter((target) => chosen.includes(target))
  const [only = shown] = some
  const start = chosen.length === 0 || some.length === all.length ? '' : some.length === 1 ? only : shown
  const { draft, change, savedBy, failed } = useDraft('accept', { where: start, reason: '', until: undefined as string | undefined })
  const { where, reason, until = dayAfter(30) } = draft
  const form = useForm({ to: '/security/cves' }, { savedBy, failed }, 'Accept')
  const places = [['', 'Everywhere'], ...(start === shown ? [[shown, listOf(some.map(titleOf))]] : []), ...all.map((target) => [target, titleOf(target)])] as [string, string][]
  const found = inPlaces(data.vulnerabilities, ids, (target) => where === '' || (where === shown ? some.includes(target) : where === target))
  const [first, ...others] = found
  // A patch or a scan can take all of them away. Nobody has meant other places then.
  if (!first) return null
  const accept = () => {
    const untilTime = endOf(until)
    form.propose.mutate(
      others.length > 0
        ? { case: 'acceptVulnerabilities', value: { vulnerabilities: found.map(({ id, targets }) => ({ id, targets })), reason, untilTime } }
        : { case: 'acceptVulnerability', value: { id: first.id, targets: first.targets, reason, untilTime } },
    )
  }
  return (
    <PanelForm title={others.length > 0 ? `Accept ${count(found.length, 'CVE')}` : `Accept ${first.id}`} word="Accept" form={form} onSubmit={accept}>
      {ids.length > 1 && (
        <ul className="flex flex-col gap-2">
          {found.map(({ id, title, targets }) => (
            <li key={id} className="text-bone-2">
              <span className="type-mono">{id}</span> {title}
              <span className="second-line">In {listOf(targets.map(titleOf))}</span>
            </li>
          ))}
        </ul>
      )}
      <p className="type-sentence text-bone-2">Nothing is repaired. {others.length > 0 ? 'They only leave the list until then, or until one' : 'It only leaves the list until then, or until it'} turns out to be worse.</p>
      {all.length > 1 && <SelectField title="Where" value={where} onChange={(where) => change({ where })} options={places} />}
      <TextField title="Reason" required value={reason} onChange={(reason) => change({ reason })} />
      <DateField title="Until" value={until} min={dayAfter(1)} max={dayAfter(mostDays)} onChange={(until) => change({ until })} />
    </PanelForm>
  )
}
