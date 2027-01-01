import { ChangeButton } from '../ui/action'
import { type Powered, powerOf } from './offers'

interface PowerProps extends Powered {
  /** What it is about, as the user knows it. */
  subject: string
  /**
   * Only the button that somebody needs first, or only the others. A row has one only if its state calls
   * for it, and everything else is in its menu.
   */
  part?: 'first' | 'others' | 'row' | 'menu'
}

/** The buttons that start, restart, and stop a workload or one of its containers. */
export function Power({ subject, part, ...powered }: PowerProps) {
  const offers = powerOf(powered)
  const inRow = part === 'row' || part === 'menu'
  const first = !inRow || offers[0]?.word === 'Start' ? 1 : 0
  const shown = part === undefined ? offers : part === 'first' || part === 'row' ? offers.slice(0, first) : offers.slice(first)
  return shown.map(({ word, change }) => <ChangeButton key={word} word={word} subject={subject} change={change} />)
}
