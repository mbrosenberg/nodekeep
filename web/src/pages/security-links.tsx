import { Link, useSearch } from '@tanstack/react-router'
import type { ScanTarget } from '../gen/nodekeep/v1/security_pb'
import { ButtonLink } from '../ui/action'
import { linkToTarget } from './place-link'

/** Leads to the row of a vulnerability in the list, and opens it. */
export function CveLink({ id }: { id: string }) {
  return (
    <Link to="/security/cves" search={{ open: id }} className="link target type-mono whitespace-nowrap">
      {id}
    </Link>
  )
}

export function PlaceLink({ target }: { target: ScanTarget }) {
  return (
    <Link {...linkToTarget(target)} className="target decoration-bone-3 font-medium wrap-anywhere underline-offset-3 hover:underline">
      {target.title}
    </Link>
  )
}

interface AcceptLinkProps {
  ids: string[]
  /** The places that somebody sees next to the button. */
  targets: string[]
}

/** Opens the panel that accepts the risk of some vulnerabilities. What a list of them shows stays. */
export function AcceptLink({ ids, targets }: AcceptLinkProps) {
  const shown = useSearch({ from: '/security/cves', shouldThrow: false })
  const [only = '', ...others] = ids
  return <ButtonLink word="Accept" label={`Accept ${others.length > 0 ? 'the chosen CVEs' : only}`} to="/security/cves/accept" search={{ ...shown, ids, targets }} resetScroll={false} />
}
