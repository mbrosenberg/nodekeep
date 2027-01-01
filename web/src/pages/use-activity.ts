import { useQuery } from '@tanstack/react-query'
import { api, Topic } from '../api'
import { type Activity, activitiesIn } from './activities'

/** Nobody tells when a run goes on to its next step. */
const every = 3000

/** What goes on right now, whoever has started it. */
export function useActivity(): Activity[] {
  const { data } = useQuery({
    queryKey: ['activity'],
    queryFn: async ({ signal }) => activitiesIn((await api.listHistory({}, { signal })).entries),
    refetchInterval: ({ state }) => (state.data?.length ? every : false),
    meta: { topics: [Topic.RUNS] },
  })
  return data ?? []
}
