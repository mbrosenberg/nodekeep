import { useFinishedRuns, useLive } from './live'
import { useResource } from './useResource'

const REFRESH_MS = 30_000

/** The stacks in the repository, compared again when a run or a new commit may have changed the result. */
export function useStacks() {
  const { git } = useLive()
  return useResource('/api/v1/admin/stacks', REFRESH_MS, `${useFinishedRuns()} ${git?.commit?.sha}`)
}
