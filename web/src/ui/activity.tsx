import { Link } from '@tanstack/react-router'
import type { Activity } from '../pages/activities'
import { useActivity } from '../pages/use-activity'
import { count } from './format'
import { Icon } from './icons'
import { Mark } from './mark'

/** Leads to the one run in progress, or to the history, which has all of them. */
const linkTo = (runs: Activity[]) => (runs[0] && runs.length === 1 ? ({ to: '/runs/$id', params: { id: runs[0].id } } as const) : ({ to: '/history' } as const))

/** What goes on right now, in a few words. */
function Words({ runs }: { runs: Activity[] }) {
  const [only, ...others] = runs
  if (!only || others.length > 0) return <span className="font-medium">{count(runs.length, 'running', 'running')}</span>
  return (
    <>
      <span className="truncate font-medium max-md:text-[15px]">{only.title}</span>
      {only.steps > 1 && (
        <span className="type-small text-bone-3 whitespace-nowrap">
          Step {only.step} of {only.steps}
        </span>
      )}
    </>
  )
}

/** The right end of the bar. */
export function ActivityLink() {
  const runs = useActivity()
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
export function ActivityLine() {
  const runs = useActivity()
  const [only, ...others] = runs
  if (!only) return null
  return (
    <Link {...linkTo(runs)} className="border-rule-1 relative flex h-11 items-center gap-2.5 border-b px-4">
      {others.length === 0 && only.steps > 1 && (
        <span aria-hidden="true" className="absolute inset-x-0 top-0 flex h-[3px] gap-1">
          {Array.from({ length: only.steps }, (_, index) => (
            <span key={index} className={`flex-1 ${index + 1 < only.step ? 'bg-bone-2' : index + 1 === only.step ? 'bg-ice' : 'bg-rule-2'}`} />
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
