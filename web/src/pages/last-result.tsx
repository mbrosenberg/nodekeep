import { Link } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import type { JobStart } from '../gen/nodekeep/v1/automation_pb'
import type { Run } from '../gen/nodekeep/v1/change_pb'
import { type About, stepOf, stepText, useRunAbout } from '../runs'
import { tookOf } from '../ui/format'
import { RunLink } from '../ui/live'
import { Mark } from '../ui/mark'
import type { NodeTime } from '../ui/node-time'
import { Line } from '../ui/parts'
import { StepScale } from '../ui/step-scale'
import { type Outcome, outcomeOf, outcomeOfLook } from './run-end'

/** What a run does now, with the way to all about it. */
function Live({ run }: { run: Run }) {
  const at = stepText(run)
  return (
    <RunLink id={run.id} className="group/live flex items-baseline gap-2">
      <Mark kind="running" turning />
      <span className="min-w-0">
        <span className="block font-medium break-words group-hover/live:underline">{run.steps[stepOf(run) - 1]?.title || run.title}</span>
        {at && (
          <span className="second-line flex items-center gap-2">
            {at} <StepScale small run={run} />
          </span>
        )}
      </span>
    </RunLink>
  )
}

interface LastResultProps {
  about: About
  run?: Run
  time: NodeTime
  /** When it has looked since that run, without another one. */
  looked?: JobStart
  /** What else somebody should know, such as why it does not start. */
  problem?: string
  more?: ReactNode
}

/** What has come out of the last run of something, or what it does now. */
export function LastResult({ about, run: last, looked, time, problem, more }: LastResultProps) {
  const live = useRunAbout(about)
  if (live) return <Live run={live} />
  const run = looked ? undefined : last
  const { mark, title, reason, back }: Outcome = run ? outcomeOf(run) : looked ? outcomeOfLook(looked) : { mark: 'none', title: 'Never ran' }
  const took = run && tookOf(run.startTime, run.endTime)
  return (
    <>
      <span className="flex items-baseline gap-2">
        <Mark kind={mark} />
        <span className="min-w-0 flex-1 break-words">
          {run ? (
            <RunLink id={run.id} className={`target block hover:underline ${mark === 'wrong' ? 'font-semibold' : 'text-bone-2'}`}>
              <span className="line-clamp-2">{title}</span>
            </RunLink>
          ) : (
            <span className={`line-clamp-3 ${mark === 'wrong' ? 'font-semibold' : looked ? 'text-bone-2' : 'text-bone-3'}`}>{title}</span>
          )}
          {reason && <span className="type-small text-bone-2 mt-0.5 line-clamp-3">{reason}</span>}
          {back && <span className="type-small text-bone-3 block">{back}</span>}
          {run?.startTime && <span className={`type-small text-bone-3 block ${reason ? '' : 'mt-0.5'}`}>{`${time.when(run.startTime)}${took && `, ${mark === 'wrong' ? 'after' : 'in'} ${took}`}`}</span>}
          {looked?.time && <span className="type-small text-bone-3 mt-0.5 block">{time.when(looked.time)}</span>}
          {more}
        </span>
      </span>
      {problem && (
        <Line mark="look" className="mt-1.5">
          {problem}
        </Line>
      )}
    </>
  )
}

/** Where a playbook is from, below its name or that of its job. */
export const Origin = ({ origin: { text, literal } }: { origin: { text: string; literal?: boolean } }) => <span className={`${literal ? 'type-mono-small' : 'type-small'} text-bone-3 mt-0.5 block break-words`}>{text}</span>

/** Leads to the page of a playbook. */
export const PlaybookLink = ({ name, children }: { name: string; children: ReactNode }) => (
  <Link to="/automation/playbook" search={{ name }} className="link target">
    {children}
  </Link>
)
