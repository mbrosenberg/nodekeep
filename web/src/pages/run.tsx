import { timestampMs } from '@bufbuild/protobuf/wkt'
import { useParams } from '@tanstack/react-router'
import { memo, type ReactNode, useEffect, useRef, useState } from 'react'
import { api, messageOf } from '../api'
import { LogLevel, type Run, type RunLogLine, RunStatus, StepStatus } from '../gen/nodekeep/v1/change_pb'
import { Button, ChangeButton } from '../ui/action'
import { clockWithSeconds, count, duration, nameOf } from '../ui/format'
import { Icon, type IconName } from '../ui/icons'
import { useNotice } from '../ui/notice-context'
import { Note, Page, Section, Status, type Tone } from '../ui/parts'
import { runStatuses } from './run-status'

/** Follows a run until its end, also after the connection was lost. */
function useRun(id: string) {
  const [state, setState] = useState<{ run?: Run; lines: RunLogLine[]; error?: unknown }>({ lines: [] })
  useEffect(() => {
    const abort = new AbortController()
    const follow = async () => {
      let run: Run | undefined
      while (!abort.signal.aborted && (!run || run.status === RunStatus.RUNNING)) {
        try {
          let lines: RunLogLine[] = []
          for await (const response of api.streamRun({ runId: id }, { signal: abort.signal })) {
            run = response.run ?? run
            lines = [...lines, ...response.lines]
            setState({ run, lines })
          }
        } catch (error) {
          if (abort.signal.aborted) return
          setState((state) => ({ ...state, error }))
        }
        // The server may be restarting, as a part of this very run.
        if (!run || run.status === RunStatus.RUNNING) await new Promise((done) => setTimeout(done, 1500))
      }
    }
    void follow()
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

const levels: Record<LogLevel, string> = {
  [LogLevel.UNSPECIFIED]: '',
  [LogLevel.INFO]: '',
  [LogLevel.WARNING]: 'text-medium',
  [LogLevel.ERROR]: 'text-critical',
}

/** How long a run has taken so far. A component of its own, because it changes each second. */
function Took({ run }: { run: Run }) {
  const [now, setNow] = useState(() => Date.now())
  const { startTime, endTime } = run
  useEffect(() => {
    if (endTime) return
    const timer = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [endTime])
  return startTime ? duration((endTime ? timestampMs(endTime) : now) - timestampMs(startTime)) : ''
}

const Log = memo(function Log({ lines, running, name }: { lines: RunLogLine[]; running: boolean; name: string }) {
  const [problems, setProblems] = useState(false)
  const box = useRef<HTMLOListElement>(null)
  const shown = problems ? lines.filter((line) => line.level > LogLevel.INFO) : lines
  useEffect(() => {
    if (running) box.current?.scrollTo({ top: box.current.scrollHeight })
  }, [shown.length, running])
  const download = () => {
    const text = lines.map((line) => `${line.time ? clockWithSeconds(line.time) : ''} ${line.text}`).join('\n')
    const link = document.createElement('a')
    link.href = URL.createObjectURL(new Blob([text], { type: 'text/plain' }))
    link.download = `${name}.log`
    link.click()
    URL.revokeObjectURL(link.href)
  }
  return (
    <Section
      title="Log"
      note={count(lines.length, 'line')}
      actions={
        <>
          <Button word="Only problems" pressed={problems} onClick={() => setProblems(!problems)} />
          <Button word="Download" onClick={download} disabled={lines.length === 0} />
        </>
      }
    >
      <ol ref={box} tabIndex={0} aria-label="Log" className="border-line bg-log max-h-[70vh] overflow-auto rounded-[10px] border py-2 text-[12.5px]">
        {shown.map((line, index) => (
          <li key={index} className={`flex gap-4 px-4 py-0.5 whitespace-pre ${levels[line.level]}`}>
            <span className="text-muted">{line.time && clockWithSeconds(line.time)}</span>
            {line.text}
          </li>
        ))}
        {running && <li className="text-muted px-4 py-0.5">waiting for more output</li>}
        {!running && shown.length === 0 && <li className="text-muted px-4 py-0.5">Nothing.</li>}
      </ol>
    </Section>
  )
})

function Fact({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div>
      <dt className="text-muted text-xs">{name}</dt>
      <dd>{children}</dd>
    </div>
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
          {running && <Button word="Cancel" onClick={() => void cancel()} />}
          {run.canUndo && <ChangeButton word="Undo" subject={run.title} change={{ case: 'undoRun', value: { runId: id } }} />}
        </>
      }
    >
      {run.status === RunStatus.FAILED && <Note title="This did not work">{run.summary}</Note>}
      <dl className="card flex flex-wrap gap-x-9 gap-y-3 px-4 py-3.5">
        <Fact name="Started by">{nameOf(run.actor)}</Fact>
        <Fact name="Started">{run.startTime && clockWithSeconds(run.startTime)}</Fact>
        <Fact name="Took">
          <Took run={run} />
        </Fact>
        <Fact name="Result">{running ? 'Not known yet' : run.summary}</Fact>
      </dl>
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
        <div className="min-w-0 flex-[3_1_480px] max-md:basis-full">
          <Log lines={lines} running={running} name={run.title} />
        </div>
      </div>
    </Page>
  )
}
