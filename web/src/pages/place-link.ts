import type { LinkProps } from '@tanstack/react-router'
import { type ScanTarget, TargetKind } from '../gen/nodekeep/v1/security_pb'
import type { IconName } from '../ui/icons'

/** How a scan names the packages of the node itself. */
export const nodeTarget = '@node'

/** Leads to what a scan has found in the node or in an image. */
export const linkToPlace = (id: string): LinkProps => (id === nodeTarget ? { to: '/nodes/security' } : { to: '/security/place', search: { id } })

/** What kind of thing a place is. */
export const placeKinds: Record<ScanTarget['kind'], { title: string; icon: IconName }> = {
  [TargetKind.UNSPECIFIED]: { title: 'Container', icon: 'box' },
  [TargetKind.NODE]: { title: 'Node', icon: 'units' },
  [TargetKind.PLATFORM]: { title: 'Platform service', icon: 'layers' },
  [TargetKind.APP]: { title: 'App', icon: 'apps' },
  [TargetKind.CONTAINER]: { title: 'Container', icon: 'box' },
}
