import type { Group } from '../gen/nodekeep/v1/people_pb'
import { Toggle } from '../ui/form'

interface GroupChoiceProps {
  groups: Group[]
  /** The names of the groups that are chosen. */
  chosen: string[]
  onChange: (chosen: string[]) => void
  /** What to say about a group. */
  text?: (group: Group) => string
}

export function GroupChoice({ groups, chosen, onChange, text }: GroupChoiceProps) {
  return (
    <fieldset className="card [&>label+label]:border-line [&>label+label]:border-t">
      <legend className="sr-only">Groups</legend>
      {groups.map((group) => (
        <Toggle
          key={group.name}
          title={group.title}
          text={text?.(group)}
          checked={chosen.includes(group.name)}
          onChange={(checked) => onChange(checked ? [...chosen, group.name] : chosen.filter((name) => name !== group.name))}
        />
      ))}
    </fieldset>
  )
}
