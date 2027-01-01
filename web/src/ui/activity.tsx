import { type Timestamp, timestampMs } from '@bufbuild/protobuf/wkt'
import { Link } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { api, messageOf } from '../api'
import { type Run, RunStatus } from '../gen/nodekeep/v1/change_pb'
import { isRestarting, stepOf, useActivity } from '../runs'
import { Button, LinkButton, Receipt, UndoButton } from './action'
import { Countdown } from './countdown'
import { count, duration } from './format'
import { Icon } from './icons'
import { Mark, type MarkKind } from './mark'
import { useNotice } from './notice-context'
import { PanelFrame } from './panel-frame'
import { allRuns, usePanel } from './panel-state'
import { Empty } from './parts'
import { useLastReceipt } from './receipts'
import { RowContext } from './row-context'
import { StepScale } from './step-scale'

/** The mark of how a run has ended. */
const endMarks: Partial<Record<RunStatus, MarkKind>> = { [RunStatus.SUCCEEDED]: 'done', [RunStatus.FAILED]: 'wrong', [RunStatus.CANCELED]: 'off' }

/** At which step a run is, or when it goes back. */
export function Where({ run }: { run: Run }) {
  if (run.trial?.endTime) return <>goes back in <Countdown to={run.trial.endTime} /></>
  return run.steps.length > 1 && `Step ${stepOf(run)} of ${run.steps.length}`
}

/** What goes on right now, in a few words. */
function useWords(): { mark: MarkKind; text: string; more?: ReactNode; only?: Run } | undefined {
  const activity = useActivity()
  const { running, failed, waiting } = activity
  const [only, ...others] = running
  if (only) {
    if (isRestarting(activity)) return { mark: 'running', text: 'Nodekeep restarts', only }
    if (others.length > 0) return { mark: 'running', text: count(running.length, 'running', 'running') }
    return { mark: 'running', text: only.title, more: <Where run={only} />, only }
  }
  if (waiting.length > 0) return { mark: 'waits', text: count(waiting.length, 'waiting', 'waiting') }
  if (failed.length > 0) return { mark: 'wrong', text: `${failed.length} failed` }
  return undefined
}

/** The right end of the bar, which opens the panel. */
export function ActivityButton() {
  const words = useWords()
  const { show } = usePanel()
  return (
    <button type="button" onClick={() => show(words?.only?.id ?? allRuns)} className={`flex min-h-8 max-w-80 min-w-0 items-center gap-2.5 font-medium ${words ? '' : 'text-bone-2 hover:text-bone-1'}`}>
      {words ? (
        <>
          <span className="sr-only">Activity:</span>
          <Mark kind={words.mark} turning={words.mark === 'running'} />
          <span className="truncate">{words.text}</span>
          <span className="type-small text-bone-3 font-normal whitespace-nowrap">{words.more}</span>
        </>
      ) : (
        <>
          <Icon name="pulse" />
          Activity
        </>
      )}
    </button>
  )
}

const line = 'border-rule-1 relative flex h-11 w-full items-center gap-2.5 border-b px-4 text-left'

/** The line above the bar of a phone: what somebody has just done, or what goes on. Its upper edge shows how far that is. */
export function ActivityLine() {
  const words = useWords()
  const receipt = useLastReceipt()
  const { show } = usePanel()
  if (receipt) {
    return (
      <div className={line}>
        <Receipt doing={receipt} />
      </div>
    )
  }
  if (!words) return null
  return (
    <button type="button" onClick={() => show(words.only?.id ?? allRuns)} className={line}>
      {words.only && <StepScale run={words.only} className="absolute inset-x-0 top-0" />}
      <span className="sr-only">Activity:</span>
      <Mark kind={words.mark} turning={words.mark === 'running'} />
      <span className="type-name truncate">{words.text}</span>
      <span className="type-small text-bone-3 whitespace-nowrap">{words.more}</span>
      <Icon name="chevron" className="text-bone-3 ml-auto -rotate-90" />
    </button>
  )
}

function Group({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section aria-label={title}>
      <h3 className="type-small text-bone-3 border-rule-2 border-b pb-1.5">{title}</h3>
      <RowContext value>
        <ul className="rows">{children}</ul>
      </RowContext>
    </section>
  )
}

const row = 'flex min-h-9 items-center gap-3 py-1.5'

const tookOf = (start?: Timestamp, end?: Timestamp) => start && end && duration(timestampMs(end) - timestampMs(start))

/** All that goes on, that waits, and that has ended lately. */
export function ActivityPanel() {
  const { running, waiting, ended } = useActivity()
  const { show } = usePanel()
  const notice = useNotice()
  const cancel = (run: Run) => api.cancelRun({ runId: run.id }).catch((error: unknown) => notice(messageOf(error)))
  return (
    <PanelFrame>
      <div className="flex flex-col gap-6">
        {running.length + waiting.length === 0 && <Empty>Nothing runs.</Empty>}
        {running.length > 0 && (
          <Group title="Running">
            {running.map((run) => (
              <li key={run.id} className={row}>
                <Mark kind="running" turning />
                <span className="min-w-0 flex-1">
                  <LinkButton className="block max-w-full truncate" onClick={() => show(run.id)}>
                    {run.title}
                  </LinkButton>
                  <span className="second-line">
                    <Where run={run} />
                  </span>
                </span>
                {run.canCancel && !run.trial && <Button word="Cancel" label={`Cancel ${run.title}`} onClick={() => void cancel(run)} />}
              </li>
            ))}
          </Group>
        )}
        {waiting.length > 0 && (
          <Group title="Waiting">
            {waiting.map(({ key, title, blocker, stop }) => (
              <li key={key} className={row}>
                <Mark kind="waits" />
                <span className="min-w-0 flex-1">
                  <span className="block truncate">{title}</span>
                  <span className="second-line">Waits for {blocker}</span>
                </span>
                <Button word="Cancel" label={`Cancel ${title}`} onClick={stop} />
              </li>
            ))}
          </Group>
        )}
        {ended.length > 0 && (
          <Group title="Ended here">
            {ended.map((run) => (
              <li key={run.id} className={row}>
                <Mark kind={endMarks[run.status] ?? 'none'} />
                <LinkButton className="min-w-0 flex-1 truncate" onClick={() => show(run.id)}>
                  {run.title}
                </LinkButton>
                <span className="type-small text-bone-3 whitespace-nowrap">{tookOf(run.startTime, run.endTime)}</span>
                {run.canUndo && <UndoButton run={run} kind="link" />}
              </li>
            ))}
          </Group>
        )}
        <Link to="/history" search={{ run: undefined }} className="link self-start">
          Show all in History
        </Link>
      </div>
    </PanelFrame>
  )
}
