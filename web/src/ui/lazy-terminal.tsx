import { lazy, Suspense } from 'react'
import { Loading } from './parts'
import { withScreenFont } from './screen-font'

// Few people ever open one, and it is as large as everything else together.
const Terminal = lazy(() => withScreenFont(import('./terminal')))

/** The shell of a run, whose code the page loads only now. */
export function LazyTerminal({ run }: { run: string }) {
  return (
    <Suspense fallback={<Loading />}>
      <Terminal run={run} />
    </Suspense>
  )
}
