import { Link, type LinkProps, useRouterState } from '@tanstack/react-router'
import { type ReactNode, useEffect } from 'react'
import { api, messageOf } from '../api'
import { type Difference, type Run, RunStatus, StepStatus, SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { canRestart, sawFailure, stepOf, useActivity } from '../runs'
import { holdPage, useNewer } from '../newer'
import { Button, ButtonLink, LinkButton, ServerLink, UndoButton } from '../ui/action'
import { CopyText } from '../ui/copy-text'
import { Countdown } from '../ui/countdown'
import { clock, dayOf, duration, nameOf, nearDay, when } from '../ui/format'
import { useNotice } from '../ui/notice-context'
import { PanelFrame } from '../ui/panel-frame'
import { usePanel } from '../ui/panel-state'
import { Line, Loading, Note, Rows } from '../ui/parts'
import { useRetry } from '../ui/propose'
import { QrCode } from '../ui/qr-code'
import { StepScale } from '../ui/step-scale'
import { type Crash, useWatchedRun } from '../watch-run'
import { toAt } from './file-path'
import { partsOf } from './log-parts'
import { Differences, RunOutput, RunSteps } from './run-parts'
import { nextMissing, reasonOf, secretsOf } from './run-reason'
import { Took } from './took'
import { useRunResult } from './use-run-result'
import { useSecrets } from './use-secrets'
import { Warnings } from './warnings'

const Literal = ({ children }: { children: ReactNode }) => <span className="type-mono">{children}</span>

/** What a run changes, if that is so little that a sentence can say it. */
function onlyOf({ differences }: Run) {
  const [only, ...others] = differences
  return only?.before && only.after && others.length === 0 ? only : undefined
}

function FromTo({ difference: only }: { difference: Difference }) {
  return (
    <>
      From <Literal>{only.before}</Literal> to <Literal>{only.after}</Literal>.{' '}
    </>
  )
}

/** When a run has started, and who wanted that. */
function Origin({ run }: { run: Run }) {
  const { show } = usePanel()
  const only = onlyOf(run)
  return (
    <p className="text-bone-2 break-words">
      {only && <FromTo difference={only} />}
      Started {run.startTime && (dayOf(run.startTime) === 'Today' ? clock(run.startTime) : when(run.startTime))} by {nameOf(run.actor)}
      {run.parentRunId && (
        <>
          , in <LinkButton onClick={() => show(run.parentRunId)}>a playbook</LinkButton>
        </>
      )}
      .
    </p>
  )
}

/** Leads to the page that shows a terminal, where it has the space that it needs. */
function TerminalLink({ run: { subjects } }: { run: Run }) {
  const container = subjects.find(({ kind }) => kind === SubjectKind.CONTAINER)
  const link: LinkProps = container ? { to: '/containers/$name/terminal', params: { name: container.name } } : { to: '/nodes/terminal' }
  return (
    <Link {...link} className="link self-start">
      Show the terminal
    </Link>
  )
}

/** What the run has made for the user who started it, such as a link. */
function Result({ run, running }: { run: string; running: boolean }) {
  const result = useRunResult(run)
  if (!result.data) return null
  const { label, value, hint, file, link } = result.data
  return (
    <section aria-label={label} className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2">
        <div className="min-w-0 flex-1 basis-40">
          <h3 className="type-heading">{label}</h3>
          <p className="type-small text-bone-3">{hint}</p>
        </div>
        {/* The run waits for whoever opens it. Other links may be for somebody else, and work only once. */}
        {link && running && <ServerLink word="Open" href={value} label="Open the link" away />}
        {file && <ButtonLink word="Change" to="/storage/files/text" search={{ ...toAt(file), shown: run, run: undefined }} />}
      </div>
      <CopyText text={value}>{link && <QrCode text={value} label="The link for the camera of a phone" />}</CopyText>
    </section>
  )
}

/** Says what a run does now, and since when. */
function Progress({ run, lost }: { run: Run; lost: boolean }) {
  const step = stepOf(run)
  const now = run.steps[step - 1]
  const back = run.trial?.endTime
  return (
    <div>
      <p className="type-small text-bone-3 flex justify-between gap-4">
        <span>{run.steps.length > 1 ? `Step ${step} of ${run.steps.length}` : 'Running'}</span>
        <span>{run.startTime && <Took from={run.startTime} />}</span>
      </p>
      <p className="mt-0.5 text-[15px] leading-[22px] font-semibold break-words">{now?.title}</p>
      <StepScale run={run} className="mt-3" />
      {lost && (
        <p className="type-sentence text-bone-2 mt-3">
          {back ? `The node does not answer. If this stays, it goes back at ${clock(back)} by itself.` : canRestart(run) ? 'Nodekeep restarts. This page reconnects by itself.' : 'The node does not answer. This page tries again by itself.'}
        </p>
      )}
    </div>
  )
}

/** How a run has ended, in a sentence or two. */
function endOf(run: Run) {
  const took = run.startTime && run.endTime ? ` in ${duration(Number(run.endTime.seconds - run.startTime.seconds) * 1000 + (run.endTime.nanos - run.startTime.nanos) / 1e6)}` : ''
  const own = run.steps.filter(({ goesBack }) => !goesBack)
  const back = run.steps.find(({ goesBack, status }) => goesBack && status === StepStatus.DONE)
  const kept = run.keptUntil ? ` Kept until ${nearDay(run.keptUntil)}.` : ''
  if (run.status === RunStatus.SUCCEEDED) return { mark: 'done' as const, text: `Done${took}.${kept}`, more: run.summary === 'Done.' ? '' : run.summary }
  if (run.status === RunStatus.CANCELED) return { mark: 'off' as const, text: back ? 'Canceled, and went back.' : 'Canceled.', more: back?.result || (run.summary === 'The run was canceled.' ? '' : run.summary) }
  const at = own.findIndex(({ status }) => status === StepStatus.FAILED) + 1
  return { mark: 'wrong' as const, text: `Failed${at > 0 && own.length > 1 ? ` at step ${at} of ${own.length}` : ''}${back ? ', and went back' : ''}.`, more: back?.result ?? '' }
}

function End({ run }: { run: Run }) {
  const { mark, text, more } = endOf(run)
  return (
    <div>
      <Line mark={mark} className="type-sentence">
        <span className="text-bone-1">
          {text} {more}
        </span>
      </Line>
      <StepScale run={run} className="mt-3" />
    </div>
  )
}

/** The value that an app has missed, if somebody can give it. */
function useMissing(crashes: Crash[]) {
  const reports = crashes.map(({ report }) => report)
  const secrets = useSecrets(reports.some((report) => report.missingVariable))
  return { reports, missing: nextMissing(reports, secrets.data) }
}

/** What happens if it goes wrong, for somebody who looks at it for the first time. */
const reads = /^(scan|check_|test_|show_|back_up|make_|open_|send_)/
const hintOf = ({ change }: Run) => (reads.test(change) ? 'It goes on if you close this.' : 'If a step fails, Nodekeep takes back what it has done.')

/** A run, with all that is known about it. */
export function RunPanel({ id }: { id: string }) {
  const { run: watched, lines, crashes, error, lost } = useWatchedRun(id)
  // The bar knows a run already before its log has come.
  const known = useActivity().running.find((run) => run.id === id)
  const run = watched ?? known
  const { close } = usePanel()
  const notice = useNotice()
  const retry = useRetry()
  const newer = useNewer()
  const { reports, missing } = useMissing(crashes)
  const isOnPageOfResult = useRouterState({ select: ({ location }) => (location.search as { shown?: string }).shown === id })
  const seen = run?.status === RunStatus.FAILED
  useEffect(() => {
    if (seen) sawFailure(id)
  }, [seen, id])
  // Whoever reads how a run has ended decides when a newer page comes.
  useEffect(() => {
    holdPage('run', true)
    return () => holdPage('run', false)
  }, [])
  if (!run) {
    return (
      <PanelFrame title="Run" foot={<Button word="Close" className="ml-auto" onClick={close} />}>
        {error ? <Note title="This cannot be loaded">{messageOf(error)}</Note> : <Loading />}
      </PanelFrame>
    )
  }
  const running = run.status === RunStatus.RUNNING
  const failed = run.status === RunStatus.FAILED
  const { warnings, rest } = partsOf(lines)
  const reason = failed ? reasonOf(run.summary, reports, missing, run.canRetry) : undefined
  const cancel = () => api.cancelRun({ runId: id }).catch((error: unknown) => notice(messageOf(error)))
  const keep = () => api.keepRun({ runId: id }).catch((error: unknown) => notice(messageOf(error)))
  const foot = run.trial ? (
    // It goes back by itself unless somebody says that they still reach the node.
    <div role="group" aria-label={run.trial.question} className="flex flex-1 flex-wrap items-center gap-x-4 gap-y-3">
      <p className="type-sentence min-w-0 flex-1 basis-44">
        {run.trial.question} {run.trial.endTime && <>It goes back in <Countdown to={run.trial.endTime} />.</>}
      </p>
      <div className="flex gap-2">
        <Button word="Keep" disabled={lost} onClick={() => void keep()} />
        <Button word="Undo" label={`Undo ${run.title}`} disabled={lost} onClick={() => void cancel()} />
      </div>
    </div>
  ) : running ? (
    <>
      <p className="type-small text-bone-3 min-w-0 flex-1 text-balance max-md:hidden">{hintOf(run)}</p>
      {run.canCancel && <Button word={run.terminal ? 'End' : 'Cancel'} kind="outlined" disabled={lost} className="max-md:flex-1" onClick={() => void cancel()} />}
    </>
  ) : (
    <div className="ml-auto flex items-center gap-2 max-md:w-full max-md:[&>*]:flex-1">
      {missing && <ButtonLink word="Add secret" kind={run.canRetry ? 'outlined' : 'filled'} to="/secrets/add" search={{ path: secretsOf(missing), name: missing.missingVariable, run: undefined }} />}
      {failed && run.canRetry && <Button word="Try again" kind="filled" disabled={retry.isPending} onClick={() => retry.mutate(id)} />}
      {newer && <Button word="Reload" onClick={() => window.location.reload()} />}
      {run.canUndo && <UndoButton run={run} kind="outlined" />}
      <Button word="Close" onClick={close} />
    </div>
  )
  return (
    <PanelFrame title={run.title} foot={foot}>
      <Origin run={run} />
      {running ? <Progress run={run} lost={lost} /> : <End run={run} />}
      {reason && (
        <div className="type-sentence">
          <p className="font-medium break-words">{reason.title}</p>
          {reason.text && <p className="text-bone-2 break-words">{reason.text}</p>}
        </div>
      )}
      {run.hasResult && !isOnPageOfResult && <Result run={id} running={running} />}
      {run.terminal && <TerminalLink run={run} />}
      {run.recorded && (
        <Link to="/nodes/terminal/$id" params={{ id }} search={{ run: undefined }} className="link self-start">
          Show the recording
        </Link>
      )}
      {warnings.length > 0 && (
        <Rows label="What to know">
          <Warnings warnings={warnings} />
        </Rows>
      )}
      {!onlyOf(run) && <Differences differences={run.differences} />}
      <RunSteps run={run} />
      {/* The log of a terminal repeats what the terminal shows. */}
      {!run.terminal && <RunOutput name={run.title} lines={rest} crashes={crashes} live={running} tail={running || failed} />}
    </PanelFrame>
  )
}
