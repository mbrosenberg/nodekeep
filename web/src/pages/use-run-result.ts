import { useQuery } from '@tanstack/react-query'
import { api } from '../api'

/** What a run has made for the user who started it. The node forgets it soon. */
export const useRunResult = (run?: string) =>
  useQuery({
    queryKey: ['run-result', run],
    queryFn: ({ signal }) => api.getRunResult({ runId: run ?? '' }, { signal }),
    enabled: run !== undefined,
    staleTime: Infinity,
    // Nobody finds a secret in the memory of the page after leaving it.
    gcTime: 0,
  })
