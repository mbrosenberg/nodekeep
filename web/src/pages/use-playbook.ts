import { api, Topic, useCall } from '../api'

/** One of the playbooks. Version zero is the newest. */
export const usePlaybook = (name: string, version: number) =>
  useCall(['playbook', name, version], (signal) => api.getPlaybook({ name, version }, { signal }), { topics: [Topic.AUTOMATION, Topic.RUNS], enabled: name !== '' })
