import { durationMs } from '@bufbuild/protobuf/wkt'
import { type ReactNode, useMemo, useState } from 'react'
import { type Difference, type Run, type RunStep, RunStatus, StepStatus } from '../gen/nodekeep/v1/change_pb'
import { Button } from '../ui/action'
import { clockWithSeconds, duration } from '../ui/format'
import { LastLines, Log, type LogLine } from '../ui/log'
import { Mark, type MarkKind } from '../ui/mark'
import type { Crash } from '../watch-run'
import { Took } from './took'

const marks: Record<StepStatus, MarkKind> = {
  [StepStatus.UNSPECIFIED]: 'waits',
  [StepStatus.PENDING]: 'waits',
  [StepStatus.RUNNING]: 'running',
  [StepStatus.DONE]: 'done',
  [StepStatus.FAILED]: 'wrong',
  [StepStatus.UNDONE]: 'off',
}

/** What a mark alone does not say to somebody who cannot see it, or who may take it for something else. */
function noteOf({ status, took }: RunStep, running: boolean) {
  const time = took && duration(durationMs(took))
  if (status === StepStatus.UNDONE) return 'taken back'
  if (status === StepStatus.PENDING && !running) return 'not done'
  return time
}

const looks: Partial<Record<MarkKind, string>> = { waits: 'text-bone-3', off: 'text-bone-3', running: 'font-semibold', wrong: 'font-semibold' }

/** Every step of a run, with what it took. */
export function RunSteps({ run }: { run: Run }) {
  const running = run.status === RunStatus.RUNNING
  return (
    <ol aria-label="Steps" className="rows border-rule-1 border-t">
      {run.steps.map((step, index) => {
        // Whoever has canceled a run has stopped a step, and nothing is wrong.
        const mark = run.status === RunStatus.CANCELED && step.status === StepStatus.FAILED ? 'off' : marks[step.status]
        const note = noteOf(step, running)
        return (
          <li key={index} className="flex items-baseline gap-3 pt-2.5 pb-[9px]">
            <Mark kind={mark} turning={mark === 'running'} />
            <span className={`min-w-0 flex-1 break-words ${looks[mark] ?? 'text-bone-2'}`}>{step.title}</span>
            <span className="type-small text-bone-3 whitespace-nowrap">{note ?? (step.startTime && running && mark === 'running' ? <Took from={step.startTime} /> : '')}</span>
          </li>
        )
      })}
    </ol>
  )
}

/** The log of a run, which is here as a whole. */
function RunLog({ name, lines, live }: { name: string; lines: LogLine[]; live: boolean }) {
  const [problems, setProblems] = useState(false)
  const shown = useMemo(() => (problems ? lines.filter((line) => line.level) : lines), [lines, problems])
  return <Log name={name} lines={shown} live={live} problems={problems} onProblems={setProblems} />
}

/** The last lines of the log, and the whole log for whoever wants it. */
export function RunOutput({ name, lines, crashes, live, tail, more }: { name: string; lines: LogLine[]; crashes: Crash[]; live: boolean; tail?: boolean; /** Another way to see more, next to the button for the log. */ more?: ReactNode }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      {crashes.map(({ report, lines }) => lines.length > 0 && <LastLines key={report.container} name={report.container} lines={lines} />)}
      {tail && !open && lines.length > 0 && (
        <div aria-hidden="true" className="bg-ground-0 type-mono-small rounded-lg px-3.5 py-2.5">
          {lines.slice(-3).map(({ key, time, text }) => (
            <p key={key} className="flex gap-2.5">
              <span className="text-bone-3">{time && clockWithSeconds(time)}</span>
              <span className="min-w-0 flex-1 truncate max-md:wrap-anywhere max-md:whitespace-normal">{text}</span>
            </p>
          ))}
        </div>
      )}
      {open && <RunLog name={name} lines={lines} live={live} />}
      <div className="flex items-baseline gap-4">
        <Button word={open ? 'Hide log' : 'Show log'} onClick={() => setOpen(!open)} />
        {more}
      </div>
    </>
  )
}

/** What is different after a run. */
export function Differences({ differences }: { differences: Difference[] }) {
  if (differences.length === 0) return null
  return (
    <dl aria-label="What changes" className="rows border-rule-1 border-t">
      {differences.map(({ label, before, after }, index) => (
        <div key={index} className="py-2">
          <dt className="type-small text-bone-3">{label}</dt>
          <dd className="break-words">{before && after ? `${before} → ${after}` : after || `Without ${before}`}</dd>
        </div>
      ))}
    </dl>
  )
}
