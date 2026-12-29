import { timestampMs } from '@bufbuild/protobuf/wkt'
import { useParams } from '@tanstack/react-router'
import { lazy, type ReactNode, Suspense, useEffect, useState } from 'react'
import { api, follow, messageOf } from '../api'
import { LogLevel, type Run, RunStatus, StepStatus, type Trial } from '../gen/nodekeep/v1/change_pb'
import { Button, ButtonLink, ChangeButton } from '../ui/action'
import { clockWithSeconds, duration, nameOf } from '../ui/format'
import { Icon, type IconName } from '../ui/icons'
import { Log, type LogLine } from '../ui/log'
import { useNotice } from '../ui/notice-context'
import { Note, Page, Section, Status, type Tone } from '../ui/parts'
import { QrCode } from '../ui/qr-code'
import { runStatuses } from './run-status'
import { useRunResult } from './use-run-result'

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

/** The time, which goes on each second unless it has stopped. */
function useNow(stopped = false) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (stopped) return
    const timer = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [stopped])
  return now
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

/** How long a run has taken so far. A component of its own, because it changes each second. */
function Took({ run }: { run: Run }) {
  const { startTime, endTime } = run
  const now = useNow(endTime !== undefined)
  return startTime ? duration((endTime ? timestampMs(endTime) : now) - timestampMs(startTime)) : ''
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
function Result({ run }: { run: string }) {
  const result = useRunResult(run)
  const [copied, setCopied] = useState(false)
  const notice = useNotice()
  if (!result.data) return null
  const { label, value, hint, file, link } = result.data
  const copy = () => navigator.clipboard.writeText(value).then(() => setCopied(true), () => notice('The browser does not allow it. Select the value instead.'))
  return (
    <Section
      title={label}
      note={hint}
      actions={file && <ButtonLink word="Change" to="/docker/volumes/$name/file" params={{ name: file.volume }} search={{ path: file.path, run }} />}
    >
      <div className="border-primary bg-log flex flex-wrap items-center gap-4 rounded-[10px] border px-4 py-3">
        {link && <QrCode text={value} label="The link for the camera of a phone" />}
        <code className="max-h-[60vh] min-w-0 flex-1 basis-60 overflow-auto break-all whitespace-pre-wrap">{value}</code>
        <Button word={copied ? 'Copied' : 'Copy'} onClick={() => void copy()} />
      </div>
    </Section>
  )
}

export function RunPage() {
  const { id } = useParams({ from: '/runs/$id' })
  const { run, lines, error } = useRun(id)
  const notice = useNotice()
  const running = run?.status === RunStatus.RUNNING
  const path = [{ title: 'History', link: { to: '/history' } as const }]
  if (!run) {
    return (
      <Page title="Run" path={path}>
        {error ? <Note title="This cannot be loaded">{messageOf(error)}</Note> : <p role="status">Loading</p>}
      </Page>
    )
  }
  const status: { tone: Tone; text: string } = runStatuses[run.status]
  const cancel = () => api.cancelRun({ runId: id }).catch((error: unknown) => notice(messageOf(error)))
  return (
    <Page
      title={run.title}
      path={path}
      status={<Status tone={status.tone}>{status.text}</Status>}
      actions={
        <>
          {running && <Button word={run.terminal ? 'End' : 'Cancel'} onClick={() => void cancel()} />}
          {run.canUndo && <ChangeButton word="Undo" subject={run.title} change={{ case: 'undoRun', value: { runId: id } }} />}
        </>
      }
    >
      {run.trial && <Question run={id} trial={run.trial} />}
      {run.status === RunStatus.FAILED && <Note title="This did not work">{run.summary}</Note>}
      {/* A trial may need what the run has made. */}
      {(run.trial || run.status === RunStatus.SUCCEEDED) && <Result run={id} />}
      <dl className="card flex flex-wrap gap-x-9 gap-y-3 px-4 py-3.5">
        <Fact name="Started by">{nameOf(run.actor)}</Fact>
        <Fact name="Started">{run.startTime && clockWithSeconds(run.startTime)}</Fact>
        <Fact name="Took">
          <Took run={run} />
        </Fact>
        <Fact name="Result">{running ? 'Not known yet' : run.summary}</Fact>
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
            <Log lines={lines} live={running} name={run.title} />
          </div>
        )}
      </div>
    </Page>
  )
}
