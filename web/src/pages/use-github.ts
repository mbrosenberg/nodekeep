import { useQuery } from '@tanstack/react-query'
import { api, Topic, useCall } from '../api'

/** The repositories that the token of Nodekeep may read. */
export const useRepositories = () => useCall(['repositories'], (signal) => api.listRepositories({}, { signal }), { topics: [Topic.SECRETS] })

/** Whose token Nodekeep has for GitHub, and whether it works. */
export const useGitHubAccount = () => useCall(['github-account'], (signal) => api.listRepositories({ account: true }, { signal }), { topics: [Topic.SECRETS] })

/** The branches of a repository. */
export const useBranches = (repository: string) =>
  useCall(['branches', repository], (signal) => api.listRepositoryBranches({ repository }, { signal }), { topics: [Topic.SECRETS], enabled: repository !== '' })

/** The playbooks in a repository. Without a branch, it is the main one. */
export const useRepositoryPlaybooks = (repository: string, ref: string) =>
  useCall(['repository-playbooks', repository, ref], (signal) => api.listRepositoryPlaybooks({ source: { repository, ref } }, { signal }), { topics: [Topic.SECRETS], enabled: repository !== '' })

/** A playbook as it is on GitHub now. Saving it needs the commit that the user has seen, so a copy from before is of no use. */
export const usePlaybookOnGitHub = ({ repository, ref, path }: { repository: string; ref: string; path: string }) =>
  useQuery({
    queryKey: ['playbook-on-github', repository, ref, path],
    queryFn: ({ signal }) => api.readPlaybook({ source: { repository, ref }, path }, { signal }),
    enabled: repository !== '' && path !== '',
    gcTime: 0,
    meta: { topics: [Topic.SECRETS] },
  })
