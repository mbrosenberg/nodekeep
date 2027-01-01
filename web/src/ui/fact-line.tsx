import { Link, type LinkProps } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { Icon } from './icons'

export interface LineFact {
  label: string
  value: ReactNode
  /** What belongs to it, in a few words. */
  more?: ReactNode
  /** Where all about it is. */
  link?: LinkProps
  /** A page outside of Nodekeep. */
  href?: string
}

/** The up to four facts that matter most about something, below its name. Each leads to more. */
export function FactLine({ label, facts }: { label: string; facts: LineFact[] }) {
  return (
    <div className="@container">
      <dl aria-label={label} className="grid grid-cols-2 gap-x-2 gap-y-4 @min-[640px]:gap-x-5 @min-[640px]:grid-cols-[minmax(max-content,1fr)_repeat(3,minmax(0,1fr))]">
        {facts.map(({ label, value, more, link, href }) => (
          <div key={label} className="flex min-w-0 flex-col gap-0.5 @min-[640px]:max-w-[40cqw] @min-[640px]:whitespace-nowrap">
            <dt className="type-small text-bone-3">{label}</dt>
            <dd className="type-name min-w-0 break-words @min-[640px]:truncate">
              {href ? (
                <a href={href} target="_blank" rel="noreferrer" className="underline-offset-3 hover:underline">
                  {value}
                  <Icon name="out" size={12} className="text-bone-3 ml-2 inline @max-[640px]:hidden" />
                </a>
              ) : link ? (
                <Link {...link} className="underline-offset-3 hover:underline">
                  {value}
                </Link>
              ) : (
                value
              )}
            </dd>
            {more && <dd className="type-small text-bone-3 min-w-0 truncate max-md:whitespace-normal">{more}</dd>}
          </div>
        ))}
      </dl>
    </div>
  )
}
