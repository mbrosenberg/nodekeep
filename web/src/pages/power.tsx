import { ChangeButton } from '../ui/action'
import { type Powered, powerOf } from './offers'

interface PowerProps extends Powered {
  /** What it is about, as the user knows it. */
  subject: string
  compact?: boolean
  /** Only the button that somebody needs first, or only the others. */
  part?: 'first' | 'others'
}

/** The buttons that start, restart, and stop a workload or one of its containers. */
export function Power({ subject, compact, part, ...powered }: PowerProps) {
  const buttons = powerOf(powered).map(({ word, change }) => <ChangeButton key={word} compact={compact} word={word} subject={subject} change={change} />)
  return part === 'first' ? buttons[0] : part === 'others' ? buttons.slice(1) : buttons
}
