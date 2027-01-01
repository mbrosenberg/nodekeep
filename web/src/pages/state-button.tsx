import { ButtonLink, ChangeButton } from '../ui/action'
import type { StateAction } from './network-states'

/** The one button for a state that is not good. */
export const StateButton = ({ word, subject, change, link }: StateAction) =>
  change ? <ChangeButton word={word} subject={subject} change={change} kind="outlined" /> : <ButtonLink word={word} label={`${word} ${subject}`} {...link} />
