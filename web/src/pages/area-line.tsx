import { type Area, type Action, lineOf, type Sentence } from '../areas/area'
import type { GetOverviewResponse } from '../gen/nodekeep/v1/overview_pb'
import type { Run } from '../gen/nodekeep/v1/change_pb'
import { Button, ButtonLink, ChangeButton } from '../ui/action'
import { LedgerLine, LevelMeter } from '../ui/ledger'
import { useRetry } from '../ui/propose'

const looks = { strong: 'font-semibold text-bone-1', mono: 'type-mono inline-block max-w-full', red: 'font-semibold text-red', orange: 'font-semibold text-orange', yellow: 'font-semibold text-yellow' }

const Words = ({ sentence }: { sentence: Sentence }) => sentence.map((piece, index) => (typeof piece === 'string' ? piece : <span key={index} className={looks[piece.look]}>{piece.text}</span>))

function Retry({ run, subject }: { run: string; subject: string }) {
  const retry = useRetry()
  return <Button word="Try again" label={`Try again: ${subject}`} disabled={retry.isPending} onClick={() => retry.mutate(run)} />
}

function ActionButton({ action }: { action: Action }) {
  const { word, subject } = action
  if ('change' in action) return <ChangeButton word={word} subject={subject} kind="outlined" change={action.change} />
  if ('retry' in action) return <Retry run={action.retry} subject={subject} />
  return <ButtonLink word={word} label={[word, subject].filter(Boolean).join(' ')} {...action.link} />
}

/** How an area is, in a line with the one thing to do about it. */
export function AreaLine({ area, all, running }: { area: Area; all: GetOverviewResponse; running: readonly Run[] }) {
  const { mark, sentence, action, about, meter } = lineOf(area, all, running)
  return (
    <LedgerLine mark={mark} title={area.title} link={area.link} about={about} action={action && <ActionButton action={action} />} meter={meter && <LevelMeter label={meter.label} value={meter.value} after={meter.after} ink={meter.color} />}>
      <Words sentence={sentence} />
    </LedgerLine>
  )
}
