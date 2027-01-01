import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { useSearch } from '@tanstack/react-router'
import { useDraft } from '../ui/draft'
import { DateField, TextField, Toggle } from '../ui/form'
import { count } from '../ui/format'
import { PanelForm } from '../ui/panel-form'
import { useForm } from '../ui/propose'
import { dayAfter } from './day-after'
import { useHardening } from './vulnerabilities'

/** Asks why rules may stay open. */
export function AcceptHardening() {
  const { rules: ids } = useSearch({ from: '/security/hardening/accept' })
  const rules = useHardening().data?.rules.filter((rule) => ids.includes(rule.id)) ?? []
  const { draft, change, savedBy, failed } = useDraft('accept', { reason: '', until: undefined as string | undefined })
  const { reason, until } = draft
  const form = useForm({ to: '/security/hardening' }, { savedBy, failed }, 'Accept')
  const [only, ...others] = rules
  if (!only) return null
  const accept = () => form.propose.mutate({ case: 'acceptHardening', value: { ruleIds: rules.map(({ id }) => id), accepted: true, reason, untilTime: until ? timestampFromDate(new Date(`${until}T23:59:00`)) : undefined } })
  return (
    <PanelForm title={others.length > 0 ? `Accept ${count(rules.length, 'rule')}` : `Accept ${only.title}`} word="Accept" form={form} onSubmit={accept}>
      {others.length > 0 && (
        <ul className="text-bone-2 flex flex-col gap-1">
          {rules.map(({ id, title }) => (
            <li key={id}>{title}</li>
          ))}
        </ul>
      )}
      <p className="type-sentence text-bone-2">Nothing is fixed. {others.length > 0 ? 'They only stop' : 'It only stops'} counting.</p>
      <TextField title="Reason" required value={reason} onChange={(reason) => change({ reason })} placeholder={others.length > 0 ? 'Why they can stay open' : 'Why it can stay open'} />
      <Toggle title="Only for a while" checked={until !== undefined} onChange={(on) => change({ until: on ? dayAfter(180) : undefined })} />
      {until !== undefined && <DateField title="Until" value={until} min={dayAfter(1)} max={dayAfter(364)} onChange={(until) => change({ until })} />}
    </PanelForm>
  )
}
