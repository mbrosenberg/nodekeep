import type { LinkProps } from '@tanstack/react-router'
import { type ScanTarget, TargetKind } from '../gen/nodekeep/v1/security_pb'
import type { IconName } from '../ui/icons'

/** How a scan names the packages of the node itself. */
export const nodeTarget = '@node'

/** Leads to what a scan has found in the node or in an image, for somebody who knows only its ID. */
export const linkToPlace = (id: string): LinkProps => (id === nodeTarget ? { to: '/nodes/security' } : { to: '/security/place', search: { id } })

/** What kind of thing a place is. */
export const placeKinds: Record<ScanTarget['kind'], { title: string; icon: IconName }> = {
  [TargetKind.UNSPECIFIED]: { title: 'Container', icon: 'box' },
  [TargetKind.NODE]: { title: 'Node', icon: 'units' },
  [TargetKind.PLATFORM]: { title: 'Platform service', icon: 'layers' },
  [TargetKind.APP]: { title: 'App', icon: 'apps' },
  [TargetKind.CONTAINER]: { title: 'Container', icon: 'box' },
}

/** Leads to the same by what runs with the image: the first app, or else the container. */
export function linkToTarget({ id, kind, workloads: [app], containers: [container] }: Pick<ScanTarget, 'id' | 'kind' | 'workloads' | 'containers'>): LinkProps {
  if (id === nodeTarget) return { to: '/nodes/security' }
  if (kind === TargetKind.APP && app) return { to: '/apps/$name/security', params: { name: app } }
  return container ? { to: '/containers/$name/security', params: { name: container } } : { to: '/security' }
}
