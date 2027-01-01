import { lazy, Suspense } from 'react'
import { Waiting } from './parts'
import { withScreenFont } from './screen-font'

// Few people ever open one, and it is as large as everything else together.
const Terminal = lazy(() => withScreenFont(import('./terminal')))

/** The shell of a run, whose code the page loads only now. */
export function LazyTerminal({ run }: { run: string }) {
  return (
    <Suspense fallback={<Waiting />}>
      <Terminal run={run} />
    </Suspense>
  )
}
