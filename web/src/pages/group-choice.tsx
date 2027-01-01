import type { Group } from '../gen/nodekeep/v1/people_pb'
import { ChoiceOfMany } from '../ui/form'

interface GroupChoiceProps {
  groups: Group[]
  /** The names of the groups that are chosen. */
  chosen: string[]
  onChange: (chosen: string[]) => void
  /** What to say about a group. */
  text?: (group: Group) => string
}

export function GroupChoice({ groups, text, ...choice }: GroupChoiceProps) {
  return <ChoiceOfMany title="Groups" options={groups.map((group) => ({ value: group.name, title: group.title, text: text?.(group) }))} {...choice} />
}
