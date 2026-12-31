import { durationMs, timestampMs } from '@bufbuild/protobuf/wkt'
import { Link, useParams } from '@tanstack/react-router'
import { type ReactNode, useEffect, useMemo, useState } from 'react'
import { api, follow, messageOf, queries } from '../api'
import { type CrashReport, LogLevel, type Run, type RunLogLine, type RunStep, RunStatus, StepStatus, type Trial } from '../gen/nodekeep/v1/change_pb'
import { Button, ButtonLink, ChangeButton, ServerLink } from '../ui/action'
import { clockWithSeconds, dayInText, duration, nameOf } from '../ui/format'
import { CopyText } from '../ui/copy-text'
import { Icon, type IconName } from '../ui/icons'
import { LazyTerminal } from '../ui/lazy-terminal'
import { LastLines, Log, type LogLine } from '../ui/log'
import { useNotice } from '../ui/notice-context'
import { Lines, Loading, Note, Page, Section, Status } from '../ui/parts'
import { useRetry } from '../ui/propose'
import type { Tone } from '../ui/tone'
import { QrCode } from '../ui/qr-code'
import { useNow } from '../ui/use-now'
import { useWayBack } from '../ui/way-back'
import { toAt } from './file-path'
import { nextMissing, reasonOf, secretsOf } from './run-reason'
import { runStatuses } from './run-status'
import { Took } from './took'
import { resultKey, useRunResult } from './use-run-result'
import { useSecrets } from './use-secrets'
import { Warnings } from './warnings'

const levels: Partial<Record<LogLevel, LogLine['level']>> = { [LogLevel.WARNING]: 'warning', [LogLevel.ERROR]: 'problem' }

const linesOf = (lines: RunLogLine[], first = 0) => lines.map((line, index): LogLine => ({ key: first + index, time: line.time, text: line.text, level: levels[line.level] }))

/** A container that did not start, with its last lines. */
interface Crash {
  report: CrashReport
  lines: LogLine[]
}

/** Follows a run until its end, also after the connection was lost. */
function useRun(id: string) {
  const [state, setState] = useState<{ run?: Run; lines: LogLine[]; crashes: Crash[]; error?: unknown }>({ lines: [], crashes: [] })
  useEffect(() => {
    const abort = new AbortController()
    // The server may restart, as a part of this very run. Then the page asks again.
    void follow(abort.signal, async () => {
      let lines: LogLine[] = []
      let run: Run | undefined
      let crashes: Crash[] = []
      try {
        for await (const response of api.streamRun({ runId: id }, { signal: abort.signal })) {
          run = response.run ?? run
          lines = [...lines, ...linesOf(response.lines, lines.length)]
          if (response.crashes.length > 0) crashes = response.crashes.map((report) => ({ report, lines: linesOf(report.lines) }))
          setState({ run, lines, crashes })
          // A run may replace its result, such as a link that is too old.
          if (run?.hasResult) void queries.invalidateQueries({ queryKey: resultKey(id) })
        }
      } catch (error) {
        if (!abort.signal.aborted) setState((state) => ({ ...state, error }))
      }
      if (run && run.status !== RunStatus.RUNNING) abort.abort()
      return run !== undefined
    })
    return () => abort.abort()
  }, [id])
  return state
}

const steps: Record<StepStatus, { icon: IconName; text: string; className: string }> = {
  [StepStatus.UNSPECIFIED]: { icon: 'clock', text: 'waiting', className: 'text-muted' },
  [StepStatus.PENDING]: { icon: 'clock', text: 'waiting', className: 'text-muted' },
  [StepStatus.RUNNING]: { icon: 'restart', text: 'running', className: 'text-running' },
  [StepStatus.DONE]: { icon: 'check', text: 'done', className: 'text-good' },
  [StepStatus.FAILED]: { icon: 'close', text: 'failed', className: 'text-critical' },
  [StepStatus.UNDONE]: { icon: 'backups', text: 'taken back', className: 'text-medium' },
}

function lookOf(step: RunStep, running: boolean) {
  const look = steps[step.status]
  if (step.goesBack && step.status === StepStatus.DONE) return { ...look, icon: 'undo' as const, className: 'text-muted' }
  return step.status === StepStatus.PENDING && !running ? { ...look, text: 'not done' } : look
}

function TryAgain({ run }: { run: string }) {
  const retry = useRetry()
  return <Button word="Try again" disabled={retry.isPending} onClick={() => retry.mutate(run)} />
}

/** Why a run has failed, and what to do about it. An app that has all variables only needs another try. */
function Reason({ run, crashes }: { run: Run; crashes: CrashReport[] }) {
  const secrets = useSecrets(crashes.some((crash) => crash.missingVariable))
  const missing = nextMissing(crashes, secrets.data)
  const { title, text } = reasonOf(run.summary, crashes, missing, run.canRetry)
  return (
    <Note
      title={title}
      action={
        (missing || run.canRetry) && (
          <>
            {missing && <ButtonLink word="Add secret" to="/secrets/add" search={{ path: secretsOf(missing), name: missing.missingVariable }} />}
            {run.canRetry && <TryAgain run={run.id} />}
          </>
        )
      }
    >
      {text}
    </Note>
  )
}

/** Asks whether everything still works, before the change goes back by itself. */
function Question({ run, trial }: { run: string; trial: Trial }) {
  const notice = useNotice()
  const now = useNow()
  const left = trial.endTime ? Math.max(0, timestampMs(trial.endTime) - now) : 0
  const keep = () => api.keepRun({ runId: run }).catch((error: unknown) => notice(messageOf(error)))
  return (
    <Note tone="high" title={trial.question} action={<Button word="Keep" onClick={() => void keep()} />}>
      Otherwise it goes back by itself in {duration(left)}.
    </Note>
  )
}

function Fact({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div>
      <dt className="text-muted text-xs">{name}</dt>
      <dd>{children}</dd>
    </div>
  )
}

/** What the run has made for the user who started it, such as a link. */
function Result({ run, running }: { run: string; running: boolean }) {
  const result = useRunResult(run)
  if (!result.data) return null
  const { label, value, hint, file, link } = result.data
  return (
    <Section
      title={label}
      note={hint}
      actions={
        <>
          {/* The run waits for whoever opens it. Other links may be for somebody else, and work only once. */}
          {link && running && <ServerLink word="Open" href={value} label="Open the link" away />}
          {file && <ButtonLink word="Change" to="/files/text" search={{ ...toAt(file), run }} replace />}
        </>
      }
    >
      <CopyText text={value}>{link && <QrCode text={value} label="The link for the camera of a phone" />}</CopyText>
    </Section>
  )
}

/** The log of a run, which is here as a whole. */
function RunLog({ name, lines, live }: { name: string; lines: LogLine[]; live: boolean }) {
  const [problems, setProblems] = useState(false)
  const shown = useMemo(() => (problems ? lines.filter((line) => line.level) : lines), [lines, problems])
  return <Log name={name} lines={shown} live={live} problems={problems} onProblems={setProblems} />
}

export function RunPage() {
  const { id } = useParams({ from: '/runs/$id' })
  const { run, lines, crashes, error } = useRun(id)
  const notice = useNotice()
  const leave = useWayBack()
  const running = run?.status === RunStatus.RUNNING
  const succeeded = run?.status === RunStatus.SUCCEEDED
  const path = [{ title: 'History', link: { to: '/history' } as const }]
  if (!run) {
    return (
      <Page title="Run" path={path}>
        {error ? <Note title="This cannot be loaded">{messageOf(error)}</Note> : <Loading />}
      </Page>
    )
  }
  const failed = run.status === RunStatus.FAILED
  const back = failed ? run.steps.find((step) => step.goesBack && step.status === StepStatus.DONE) : undefined
  const status: { tone: Tone; text: string } = runStatuses[run.status]
  // The log begins with what the user should know.
  const others = lines.findIndex((line) => line.level !== 'warning')
  const warnings = others < 0 ? lines : lines.slice(0, others)
  const cancel = () => api.cancelRun({ runId: id }).catch((error: unknown) => notice(messageOf(error)))
  return (
    <Page
      title={run.title}
      path={path}
      status={<Status tone={status.tone}>{back ? `${status.text}, went back` : status.text}</Status>}
      actions={
        <>
          {running ? <Button word={run.terminal ? 'End' : 'Cancel'} onClick={() => void cancel()} /> : <Button word="OK" onClick={() => leave(succeeded)} />}
          {run.recorded && <ButtonLink word="Show" label="Show the recording" to="/nodes/terminal/$id" params={{ id }} />}
          {run.canUndo && !run.keptUntil && <ChangeButton word="Undo" subject={run.title} change={{ case: 'undoRun', value: { runId: id } }} />}
        </>
      }
    >
      {run.keptUntil && (
        <Note tone="calm" title={`Removed. Kept until ${dayInText(run.keptUntil)}.`} action={<ChangeButton word="Undo" subject={run.title} change={{ case: 'undoRun', value: { runId: id } }} />} />
      )}
      {run.trial && <Question run={id} trial={run.trial} />}
      {run.hasResult && <Result run={id} running={running} />}
      {warnings.length > 0 && (
        <Lines>
          <Warnings warnings={warnings.map(({ text }) => text)} />
        </Lines>
      )}
      <dl className="card flex flex-wrap gap-x-9 gap-y-3 px-4 py-3.5">
        <Fact name="Started by">
          {nameOf(run.actor)}
          {run.parentRunId && (
            <>
              {', in '}
              <Link to="/runs/$id" params={{ id: run.parentRunId }} className="link">
                a playbook
              </Link>
            </>
          )}
        </Fact>
        <Fact name="Started">{run.startTime && clockWithSeconds(run.startTime)}</Fact>
        <Fact name="Took">
          <Took run={run} />
        </Fact>
        {back?.result && <Fact name="Now">{back.result}</Fact>}
        {!failed && <Fact name="Result">{!running ? run.summary : run.trial ? 'Not known yet' : 'Not known yet. It goes on if you leave this page.'}</Fact>}
      </dl>
      {failed && <Reason run={run} crashes={crashes.map(({ report }) => report)} />}
      {run.terminal && <LazyTerminal run={id} />}
      <div className="flex flex-wrap items-start gap-5">
        <div className="min-w-0 flex-[1_1_280px]">
          <Section title="Steps">
            <ol aria-live="polite" className="card flex flex-col gap-3 px-4 py-4">
              {run.steps.map((step, index) => {
                const { icon, text, className } = lookOf(step, running)
                return (
                  <li key={index} className="flex gap-3">
                    <span className={`flex size-6 flex-none items-center justify-center rounded-full border-[1.5px] ${className}`}>
                      <Icon name={icon} size={12} />
                    </span>
                    <span>
                      <span className="font-semibold">{step.title}</span>
                      <span className="text-muted block">{step.took ? `${text}, ${duration(durationMs(step.took))}` : text}</span>
                    </span>
                  </li>
                )
              })}
            </ol>
          </Section>
        </div>
        {/* The log of a terminal repeats what the terminal shows. */}
        {!run.terminal && (
          <div className="flex min-w-0 flex-[3_1_480px] flex-col gap-6 max-md:basis-full">
            {crashes.map(({ report, lines }) => lines.length > 0 && <LastLines key={report.container} name={report.container} lines={lines} />)}
            <RunLog lines={lines.slice(warnings.length)} live={running} name={run.title} />
          </div>
        )}
      </div>
    </Page>
  )
}
