import { api, Topic, useCall } from '../api'

/** Which data can go to another disk, and where to. The node looks at all files to find out how much it is, so the sizes come later. */
export function useMoveOptions() {
  const topics = { topics: [Topic.NODE, Topic.DOCKER, Topic.WORKLOADS] }
  const options = useCall(['move-options'], (signal) => api.getMoveOptions({}, { signal }), topics)
  const measured = useCall(['move-options', 'sizes'], (signal) => api.getMoveOptions({ sizes: true }, { signal }), topics)
  return { ...options, data: measured.data ?? options.data }
}
