import { useQuery } from '@tanstack/react-query'
import { api } from '../api'

export const resultKey = (run?: string) => ['run-result', run]

/** What a run has made for the user who started it. The node forgets it soon, so whoever works on it asks only once. */
export const useRunResult = (run?: string, once?: boolean) =>
  useQuery({
    queryKey: resultKey(run),
    queryFn: ({ signal }) => api.getRunResult({ runId: run ?? '' }, { signal }),
    enabled: ({ state }) => run !== undefined && !(once && state.data),
    staleTime: Infinity,
    // Nobody finds a secret in the memory of the page after leaving it.
    gcTime: 0,
  })
