import type { GetContainerResponse } from '../gen/nodekeep/v1/container_pb'
import type { PageProps } from '../ui/parts'

/** The pages above the page of a container: those of its app, or the list that it is in. */
export function pathOf({ workload, workloadTitle, platform }: GetContainerResponse): NonNullable<PageProps['path']> {
  if (platform) return [{ title: 'Nodes', link: { to: '/nodes' } }, { title: 'Platform', link: { to: '/nodes/platform' } }]
  if (!workload) return [{ title: 'Apps', link: { to: '/apps' } }]
  return [{ title: 'Apps', link: { to: '/apps' } }, { title: workloadTitle, link: { to: '/apps/$name', params: { name: workload } } }]
}
