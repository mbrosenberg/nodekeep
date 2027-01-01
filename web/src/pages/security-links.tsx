import { Link, useSearch } from '@tanstack/react-router'
import type { ScanTarget } from '../gen/nodekeep/v1/security_pb'
import { ButtonLink } from '../ui/action'
import { linkToPlace } from './place-link'

/** Leads to the row of a vulnerability in the list, and opens it. */
export function CveLink({ id }: { id: string }) {
  return (
    <Link to="/security/cves" search={{ open: id }} className="link type-mono whitespace-nowrap">
      {id}
    </Link>
  )
}

export function PlaceLink({ target }: { target: ScanTarget }) {
  return (
    <Link {...linkToPlace(target.id)} className="decoration-bone-3 font-medium wrap-anywhere underline-offset-3 hover:underline">
      {target.title}
    </Link>
  )
}

/** Opens the panel that accepts the risk of some vulnerabilities. What a list of them shows stays. */
export function AcceptLink({ ids }: { ids: string[] }) {
  const shown = useSearch({ from: '/security/cves', shouldThrow: false })
  const [only = '', ...others] = ids
  return <ButtonLink word="Accept" label={`Accept ${others.length > 0 ? 'the chosen CVEs' : only}`} to="/security/cves/accept" search={{ ...shown, ids }} resetScroll={false} />
}
