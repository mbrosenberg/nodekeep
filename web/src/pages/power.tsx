import { ChangeButton } from '../ui/action'
import { type Powered, powerOf } from './offers'

interface PowerProps extends Powered {
  /** What it is about, as the user knows it. */
  subject: string
  compact?: boolean
}

/** The buttons that restart, stop, and start a workload or one of its containers. */
export function Power({ subject, compact, ...powered }: PowerProps) {
  return powerOf(powered).map(({ word, change }) => <ChangeButton key={word} compact={compact} word={word} subject={subject} change={change} />)
}
