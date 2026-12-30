import { timestampMs } from '@bufbuild/protobuf/wkt'
import { Link, useParams } from '@tanstack/react-router'
import { lazy, type ReactNode, Suspense, useEffect, useMemo, useState } from 'react'
import { api, follow, messageOf, queries } from '../api'
import { LogLevel, type Run, RunStatus, StepStatus, type Trial } from '../gen/nodekeep/v1/change_pb'
import { Button, ButtonLink, ChangeButton, ServerLink } from '../ui/action'
import { clockWithSeconds, duration, nameOf } from '../ui/format'
import { CopyText } from '../ui/copy-text'
import { Icon, type IconName } from '../ui/icons'
import { Log, type LogLine } from '../ui/log'
import { useNotice } from '../ui/notice-context'
import { Lines, Note, Page, Section, Status } from '../ui/parts'
import type { Tone } from '../ui/tone'
import { QrCode } from '../ui/qr-code'
import { useNow } from '../ui/use-now'
import { useWayBack } from '../ui/way-back'
import { runStatuses } from './run-status'
import { Took } from './took'
import { resultKey, useRunResult } from './use-run-result'
import { Warnings } from './warnings'

// Few people ever open one, and it is as large as everything else together.
const Terminal = lazy(() => import('../ui/terminal'))

const levels: Partial<Record<LogLevel, LogLine['level']>> = { [LogLevel.WARNING]: 'warning', [LogLevel.ERROR]: 'problem' }

/** Follows a run until its end, also after the connection was lost. */
function useRun(id: string) {
  const [state, setState] = useState<{ run?: Run; lines: LogLine[]; error?: unknown }>({ lines: [] })
  useEffect(() => {
    const abort = new AbortController()
    // The server may restart, as a part of this very run. Then the page asks again.
    void follow(abort.signal, async () => {
      let lines: LogLine[] = []
      let run: Run | undefined
      try {
        for await (const response of api.streamRun({ runId: id }, { signal: abort.signal })) {
          run = response.run ?? run
          const count = lines.length
          lines = [...lines, ...response.lines.map((line, index): LogLine => ({ key: count + index, time: line.time, text: line.text, level: levels[line.level] }))]
          setState({ run, lines })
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
          {file && <ButtonLink word="Change" to="/docker/volumes/$name/file" params={{ name: file.volume }} search={{ path: file.path, run }} replace />}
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
  const { run, lines, error } = useRun(id)
  const notice = useNotice()
  const leave = useWayBack()
  const running = run?.status === RunStatus.RUNNING
  const succeeded = run?.status === RunStatus.SUCCEEDED
  const path = [{ title: 'History', link: { to: '/history' } as const }]
  if (!run) {
    return (
      <Page title="Run" path={path}>
        {error ? <Note title="This cannot be loaded">{messageOf(error)}</Note> : <p role="status">Loading</p>}
      </Page>
    )
  }
  const status: { tone: Tone; text: string } = runStatuses[run.status]
  // The log begins with what the user should know.
  const others = lines.findIndex((line) => line.level !== 'warning')
  const warnings = others < 0 ? lines : lines.slice(0, others)
  const cancel = () => api.cancelRun({ runId: id }).catch((error: unknown) => notice(messageOf(error)))
  return (
    <Page
      title={run.title}
      path={path}
      status={<Status tone={status.tone}>{status.text}</Status>}
      actions={
        <>
          {running ? <Button word={run.terminal ? 'End' : 'Cancel'} onClick={() => void cancel()} /> : <Button word="OK" onClick={() => leave(succeeded)} />}
          {run.canUndo && <ChangeButton word="Undo" subject={run.title} change={{ case: 'undoRun', value: { runId: id } }} />}
        </>
      }
    >
      {run.trial && <Question run={id} trial={run.trial} />}
      {run.status === RunStatus.FAILED && <Note title="This did not work">{run.summary}</Note>}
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
        <Fact name="Result">{!running ? run.summary : run.trial ? 'Not known yet' : 'Not known yet. It goes on if you leave this page.'}</Fact>
      </dl>
      {run.terminal && (
        <Suspense fallback={<p role="status">Loading</p>}>
          <Terminal run={id} />
        </Suspense>
      )}
      <div className="flex flex-wrap items-start gap-5">
        <div className="min-w-0 flex-[1_1_280px]">
          <Section title="Steps">
            <ol aria-live="polite" className="card flex flex-col gap-3 px-4 py-4">
              {run.steps.map((step, index) => {
                const { icon, text, className } = steps[step.status]
                return (
                  <li key={index} className="flex gap-3">
                    <span className={`flex size-6 flex-none items-center justify-center rounded-full border-[1.5px] ${className}`}>
                      <Icon name={icon} size={12} />
                    </span>
                    <span>
                      <span className="font-semibold">{step.title}</span>
                      <span className="text-muted block">{text}</span>
                    </span>
                  </li>
                )
              })}
            </ol>
          </Section>
        </div>
        {/* The log of a terminal repeats what the terminal shows. */}
        {!run.terminal && (
          <div className="min-w-0 flex-[3_1_480px] max-md:basis-full">
            <RunLog lines={lines.slice(warnings.length)} live={running} name={run.title} />
          </div>
        )}
      </div>
    </Page>
  )
}
