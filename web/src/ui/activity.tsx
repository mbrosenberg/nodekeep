import { Link } from '@tanstack/react-router'
import type { Run } from '../gen/nodekeep/v1/change_pb'
import { stepOf, useRunning } from '../runs'
import { count } from './format'
import { Icon } from './icons'
import { Mark } from './mark'

/** Leads to the one run in progress, or to the history, which has all of them. */
const linkTo = (runs: readonly Run[]) => (runs[0] && runs.length === 1 ? ({ to: '/runs/$id', params: { id: runs[0].id } } as const) : ({ to: '/history' } as const))

/** What goes on right now, in a few words. */
function Words({ runs }: { runs: readonly Run[] }) {
  const [only, ...others] = runs
  if (!only || others.length > 0) return <span className="font-medium">{count(runs.length, 'running', 'running')}</span>
  return (
    <>
      <span className="truncate font-medium max-md:text-[15px]">{only.title}</span>
      {only.steps.length > 1 && (
        <span className="type-small text-bone-3 whitespace-nowrap">
          Step {stepOf(only)} of {only.steps.length}
        </span>
      )}
    </>
  )
}

/** The right end of the bar. */
export function ActivityLink() {
  const runs = useRunning()
  if (runs.length === 0) {
    return (
      <Link to="/history" className="text-bone-2 hover:text-bone-1 flex min-h-8 items-center gap-2 font-medium">
        <Icon name="pulse" />
        Activity
      </Link>
    )
  }
  return (
    <Link {...linkTo(runs)} className="flex min-h-8 max-w-80 min-w-0 items-center gap-2.5">
      <span className="sr-only">Activity:</span>
      <Mark kind="running" turning />
      <Words runs={runs} />
    </Link>
  )
}

/** The line above the bar of a phone, while something runs. Its upper edge shows how far the run is. */
export function ActivityLine({ onClick }: { onClick: () => void }) {
  const runs = useRunning()
  const [only, ...others] = runs
  if (!only) return null
  const step = stepOf(only)
  return (
    <Link {...linkTo(runs)} onClick={onClick} className="border-rule-1 relative flex h-11 items-center gap-2.5 border-b px-4">
      {others.length === 0 && only.steps.length > 1 && (
        <span aria-hidden="true" className="absolute inset-x-0 top-0 flex h-[3px] gap-1">
          {only.steps.map((_, index) => (
            <span key={index} className={`flex-1 ${index + 1 < step ? 'bg-bone-2' : index + 1 === step ? 'bg-ice' : 'bg-rule-2'}`} />
          ))}
        </span>
      )}
      <span className="sr-only">Activity:</span>
      <Mark kind="running" turning />
      <Words runs={runs} />
      <Icon name="chevron" className="text-bone-3 ml-auto -rotate-90" />
    </Link>
  )
}
