import { useQuery } from '@tanstack/react-query'
import { api } from '../api'

export const resultKey = (run?: string) => ['run-result', run]

/** What a run has made for the user who started it. The node forgets it soon. */
export const useRunResult = (run?: string) =>
  useQuery({
    queryKey: resultKey(run),
    queryFn: ({ signal }) => api.getRunResult({ runId: run ?? '' }, { signal }),
    enabled: run !== undefined,
    staleTime: Infinity,
    // Nobody finds a secret in the memory of the page after leaving it.
    gcTime: 0,
  })
