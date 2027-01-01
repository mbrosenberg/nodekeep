import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { useSearch } from '@tanstack/react-router'
import type { ListVulnerabilitiesResponse } from '../gen/nodekeep/v1/security_pb'
import { useDraft } from '../ui/draft'
import { DateField, SelectField, TextField } from '../ui/form'
import { count } from '../ui/format'
import { PanelForm } from '../ui/panel-form'
import { useForm } from '../ui/propose'
import { dayAfter } from './day-after'
import { indexOf } from './patches'
import { useSecurity } from './vulnerabilities'

/** Lets vulnerabilities leave the list for a while. */
export function AcceptVulnerabilities() {
  const { ids } = useSearch({ from: '/security/cves/accept' })
  const { data } = useSecurity()
  return data && <AcceptForm ids={ids} data={data} />
}

function AcceptForm({ ids, data }: { ids: string[]; data: ListVulnerabilitiesResponse }) {
  const places = data.vulnerabilities.filter(({ id }) => ids.includes(id))
  const { targets } = indexOf(data)
  const titles = new Map(places.map(({ target }) => [target, targets.get(target)?.title ?? target]))
  const { draft, change, savedBy, failed } = useDraft('accept', { where: '', reason: '', until: undefined as string | undefined })
  const { reason, until = dayAfter(30) } = draft
  const form = useForm({ to: '/security/cves' }, { savedBy, failed }, 'Accept')
  // A scan can take one away, and a place may be repaired by now.
  const found = new Map(places.map(({ id, title }) => [id, title]))
  const where = found.size === 1 && titles.has(draft.where) ? draft.where : ''
  const [first] = found.keys()
  if (first === undefined) return null
  const accept = () => {
    const untilTime = timestampFromDate(new Date(`${until}T23:59:00`))
    const all = [...found.keys()].map((id) => ({ id, targets: where ? [where] : [...new Set(places.filter((place) => place.id === id).map(({ target }) => target))], reason, untilTime }))
    const [only, ...others] = all
    if (only) form.propose.mutate(others.length > 0 ? { case: 'acceptVulnerabilities', value: { vulnerabilities: all } } : { case: 'acceptVulnerability', value: only })
  }
  return (
    <PanelForm title={found.size > 1 ? `Accept ${count(found.size, 'CVE')}` : `Accept ${first}`} word="Accept" form={form} onSubmit={accept}>
      {found.size > 1 && (
        <ul className="text-bone-2 flex flex-col gap-1">
          {[...found].map(([id, title]) => (
            <li key={id}>
              <span className="type-mono">{id}</span> {title}
            </li>
          ))}
        </ul>
      )}
      <p className="type-sentence text-bone-2">Nothing is repaired. {found.size > 1 ? 'They only leave the list until then, or until one' : 'It only leaves the list until then, or until it'} turns out to be worse.</p>
      {found.size === 1 && titles.size > 1 && <SelectField title="Where" value={where} onChange={(where) => change({ where })} options={[['', 'Everywhere'], ...titles]} />}
      <TextField title="Reason" required value={reason} onChange={(reason) => change({ reason })} />
      <DateField title="Until" value={until} min={dayAfter(1)} max={dayAfter(365)} onChange={(until) => change({ until })} />
    </PanelForm>
  )
}
