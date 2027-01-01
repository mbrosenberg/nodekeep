import { ChangeButton } from '../ui/action'
import { neededOf, type Part, partOf, type Powered, powerOf } from './offers'

interface PowerProps extends Powered {
  /** What it is about, as the user knows it. */
  subject: string
  part?: Part
}

/** The buttons that start, restart, and stop a workload or one of its containers. */
export function Power({ subject, part, ...powered }: PowerProps) {
  return partOf(powerOf(powered), part, neededOf(powered)).map(({ word, change }) => <ChangeButton key={word} word={word} subject={subject} change={change} />)
}
