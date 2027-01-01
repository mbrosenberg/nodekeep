import { Link } from '@tanstack/react-router'
import { Icon } from './icons'
import type { Step } from './parts'

/** Leads to the page above, on a phone. */
export const Above = ({ step: { title, link } }: { step: Step }) => (
  <Link {...link} aria-label={`Back to ${title}`} className="type-name text-bone-2 flex min-h-11 min-w-0 items-center gap-1.5">
    <Icon name="chevron" className="rotate-180" />
    <span className="truncate">{title}</span>
  </Link>
)
