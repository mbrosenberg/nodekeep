import type { LinkProps } from '@tanstack/react-router'

/** How a scan names the packages of the node itself. */
export const nodeTarget = '@node'

/** Leads to what a scan has found in the node or in an image. */
export const linkToPlace = (id: string): LinkProps => (id === nodeTarget ? { to: '/nodes/security' } : { to: '/security/place', search: { id } })
