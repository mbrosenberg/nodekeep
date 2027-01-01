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
  // Somebody may have removed a group that is chosen.
  const names = groups.map((group) => group.name)
  return (
    <fieldset data-rows className="[&>label+label]:border-rule-1 [&>label+label]:border-t">
      <legend className="sr-only">Groups</legend>
      {groups.map((group) => (
        <Toggle
          key={group.name}
          title={group.title}
          text={text?.(group)}
          checked={chosen.includes(group.name)}
          onChange={(checked) => onChange(names.filter((name) => (name === group.name ? checked : chosen.includes(name))))}
        />
      ))}
    </fieldset>
  )
}
