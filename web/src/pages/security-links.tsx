import { Link } from '@tanstack/react-router'
import type { ScanTarget } from '../gen/nodekeep/v1/security_pb'
import { ButtonLink } from '../ui/action'
import { linkToPlace } from './place-link'

export function CveLink({ id }: { id: string }) {
  return (
    <Link to="/security/cves/$id" params={{ id }} className="link type-mono">
      {id}
    </Link>
  )
}

export function PlaceLink({ target }: { target: ScanTarget }) {
  return (
    <Link {...linkToPlace(target.id)} className="link font-medium wrap-anywhere">
      {target.title}
    </Link>
  )
}

/** Leads to the form that accepts the risk of a vulnerability. */
export function AcceptLink({ id }: { id: string }) {
  return <ButtonLink word="Accept" label={`Accept ${id}`} to="/security/cves/$id" params={{ id }} hash="accept" />
}
