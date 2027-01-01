import { timestampMs } from '@bufbuild/protobuf/wkt'
import { Link } from '@tanstack/react-router'
import type { ComponentProps, ReactNode } from 'react'
import type { Run } from '../gen/nodekeep/v1/change_pb'
import { type About, doingOf, stepOf, useRunAbout } from '../runs'
import { duration, roughly } from './format'
import { Mark } from './mark'
import { StepScale } from './step-scale'
import { useNow } from './use-now'

interface RunLinkProps extends Pick<ComponentProps<'a'>, 'aria-label' | 'className'> {
  id: string
  children: ReactNode
}

/** Shows a run in the panel. The page stays. */
export const RunLink = ({ id, className = 'link', ...link }: RunLinkProps) => <Link to="." search={((shown: object) => ({ ...shown, run: id })) as never} hash replace resetScroll={false} className={className} {...link} />

/** A run in the header of what it changes. It opens the panel. */
export function LiveLine({ run }: { run: Run }) {
  const at = run.steps.length > 1 ? `Step ${stepOf(run)} of ${run.steps.length}` : ''
  return (
    <RunLink id={run.id} aria-label={`${doingOf(run)}${at && `, ${at}`}. Show the run`} className="type-sentence text-bone-2 inline-flex min-h-7 items-center gap-2 whitespace-nowrap">
      <Mark kind="running" />
      <span className="text-bone-1 font-medium">{doingOf(run)}</span>
      {at}
      <StepScale small run={run} />
    </RunLink>
  )
}

function Since({ run }: { run: Run }) {
  const now = useNow()
  if (!run.startTime) return null
  const time = Math.max(0, now - timestampMs(run.startTime))
  return `for ${time < 60_000 ? duration(time) : roughly(time)}`
}

/** The state of something in a row: what a run does with it, or else how it is. */
export function LiveState({ about, children }: { about: About; children: ReactNode }) {
  const run = useRunAbout(about)
  if (!run) return children
  return (
    <span>
      <span className="inline-flex items-baseline gap-2 font-medium whitespace-nowrap">
        <Mark kind="running" />
        {doingOf(run)}
      </span>
      <span className="second-line pl-4">
        <Since run={run} />
      </span>
    </span>
  )
}
