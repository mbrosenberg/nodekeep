import type { ListJobsResponse } from '../gen/nodekeep/v1/automation_pb'
import { Choice, DaysField, Fields, type Option, SelectField, TimeField } from '../ui/form'
import { daysFor, daysOf, hoursText, type TimeDraft } from './job-draft'
import { useSession } from './use-session'

interface WhenFieldsProps {
  value: TimeDraft
  onChange: (changed: Partial<TimeDraft>) => void
  apps: { name: string; title: string }[]
  timeZone: ListJobsResponse['timeZone']
  /** A job of Nodekeep runs at its time, whatever happens. */
  builtIn?: boolean
}

const everyHours = [1, 2, 3, 4, 6, 8, 12]

/** When a job starts. */
export function WhenFields({ value, onChange, apps, timeZone, builtIn }: WhenFieldsProps) {
  const node = useSession().data?.node?.name
  const hours = Number(value.hours)
  const options: Option<TimeDraft['kind']>[] = [
    {
      value: 'daily',
      title: 'At a time',
      text: 'Every day, or on some days of the week.',
      more: (
        <>
          <Fields>
            <SelectField title="On" value={daysOf(value.days)} onChange={(answer) => onChange({ days: daysFor(answer) })} options={[['all', 'Every day'], ['weekdays', 'Monday to Friday'], ['some', 'Some days']]} hint={`Times are those of ${node ? `${node}, ` : ''}${timeZone}.`} />
            <TimeField title="At" value={value.time} onChange={(time) => onChange({ time })} />
          </Fields>
          {daysOf(value.days) === 'some' && <DaysField title="Days" value={value.days} onChange={(days) => onChange({ days })} />}
        </>
      ),
    },
    {
      value: 'hours',
      title: 'Every few hours',
      text: 'Counted from midnight.',
      more: (
        <Fields>
          <SelectField title="Every" value={value.hours} onChange={(hours) => onChange({ hours })} options={[...new Set([...everyHours, hours])].toSorted((a, b) => a - b).map((hours) => [String(hours), hours === 1 ? 'hour' : `${hours} hours`])} hint={hoursText(hours)} />
        </Fields>
      ),
    },
  ]
  if (!builtIn) {
    options.push(
      {
        value: 'version',
        title: 'After a new version of an app',
        text: apps.length > 0 ? 'When the job New versions finds one. It looks every hour.' : 'There is no app yet.',
        disabled: apps.length === 0,
        more: (
          <Fields>
            <SelectField title="New version of" required value={value.app} onChange={(app) => onChange({ app })} options={[['', 'Choose an app'], ...apps.map((app): [string, string] => [app.name, app.title])]} />
          </Fields>
        ),
      },
      { value: 'hand', title: 'Only when I press Run', text: 'It has no time of its own.' },
    )
  }
  return <Choice label="When" options={options} value={value.kind} onChange={(kind) => onChange({ kind })} />
}
