import { Link, type LinkProps, useRouterState } from '@tanstack/react-router'
import { type ReactNode, useEffect } from 'react'
import { messageOf } from '../api'
import { type Difference, type Run, RunStatus, StepStatus, SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { canRestart, sawFailure, stepOf, stepText, useIsNewFailure, useRunning } from '../runs'
import { holdPage, useNewer } from '../newer'
import { Button, ButtonLink, LinkButton, ServerLink, UndoButton } from '../ui/action'
import { CopyText } from '../ui/copy-text'
import { clock, dayOf, nameOf, nearDay, tookOf, when } from '../ui/format'
import { PanelFrame } from '../ui/panel-frame'
import { usePanel } from '../ui/panel-state'
import { Line, Loading, Note, Rows } from '../ui/parts'
import { useRetry } from '../ui/propose'
import { QrCode } from '../ui/qr-code'
import { useRunControl } from '../ui/run-control'
import { StepScale } from '../ui/step-scale'
import { TrialQuestion } from '../ui/trial'
import { type Crash, useWatchedRun } from '../watch-run'
import { toAt } from './file-path'
import { useLogParts } from './log-parts'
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
  const now = run.steps[stepOf(run) - 1]
  const back = run.trial?.endTime
  return (
    <div>
      <p className="type-small text-bone-3 flex justify-between gap-4">
        <span>{stepText(run) || 'Running'}</span>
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
  const took = tookOf(run.startTime, run.endTime)
  const own = run.steps.filter(({ goesBack }) => !goesBack)
  const back = run.steps.find(({ goesBack, status }) => goesBack && status === StepStatus.DONE)
  const kept = run.keptUntil ? ` Kept until ${nearDay(run.keptUntil)}.` : ''
  if (run.status === RunStatus.SUCCEEDED) return { mark: 'done' as const, text: `Done${took && ` in ${took}`}.${kept}`, more: run.summary === 'Done.' ? '' : run.summary }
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

/** What happens if it goes wrong, or what Undo brings back, for somebody who looks at it for the first time. */
function hintOf(run: Run) {
  if (run.status === RunStatus.RUNNING) return run.takesBack ? 'If a step fails, Nodekeep takes back what it has done.' : 'It goes on if you close this.'
  const only = onlyOf(run)
  return run.canUndo && only ? `Undo goes back to ${only.before}.` : ''
}

const Hint = ({ run }: { run: Run }) => <p className="type-small text-bone-3 min-w-0 flex-1 text-balance break-words max-md:hidden">{hintOf(run)}</p>

/** A run, with all that is known about it. */
export function RunPanel({ id }: { id: string }) {
  const { run: watched, lines, crashes, error, lost } = useWatchedRun(id)
  // The bar knows a run already before its log has come.
  const known = useRunning((run) => run.id === id)
  const run = watched ?? known
  const { close } = usePanel()
  const { cancel } = useRunControl()
  const retry = useRetry()
  const newer = useNewer()
  const { reports, missing } = useMissing(crashes)
  const isOnPageOfResult = useRouterState({ select: ({ location }) => (location.search as { shown?: string }).shown === id })
  const { warnings, rest } = useLogParts(lines, run)
  // The bar can hear of the failure after the panel.
  const seen = useIsNewFailure(id) && run?.status === RunStatus.FAILED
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
  const reason = failed ? reasonOf(run.summary, reports, missing, run.canRetry) : undefined
  const foot = run.trial ? (
    // It goes back by itself unless somebody says that they still reach the node.
    <TrialQuestion run={run} lost={lost} />
  ) : running ? (
    <>
      <Hint run={run} />
      {run.canCancel && <Button word={run.terminal ? 'End' : 'Cancel'} kind="outlined" disabled={lost} className="max-md:flex-1" onClick={() => cancel(id)} />}
    </>
  ) : (
    <>
      <Hint run={run} />
      <div className="ml-auto flex items-center gap-2 max-md:w-full max-md:[&>*]:flex-1">
        {missing && <ButtonLink word="Add secret" kind={run.canRetry ? 'outlined' : 'filled'} to="/secrets/add" search={{ path: secretsOf(missing), name: missing.missingVariable, run: undefined }} />}
        {failed && run.canRetry && <Button word="Try again" kind="filled" disabled={retry.isPending} onClick={() => retry.mutate(id)} />}
        {newer && <Button word="Reload" onClick={() => window.location.reload()} />}
        {run.canUndo && <UndoButton run={run} kind="outlined" />}
        <Button word="Close" onClick={close} />
      </div>
    </>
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
      {!run.terminal && <RunOutput name={run.title} lines={rest} crashes={crashes} live={running} tail />}
    </PanelFrame>
  )
}
