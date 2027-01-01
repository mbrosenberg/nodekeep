import { Link, type LinkProps } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { Slot } from './action'
import { Mark, type MarkKind } from './mark'
import { RowContext } from './row-context'

export interface LedgerLine {
  mark: MarkKind
  title: string
  link: LinkProps
  /** How it is, in a sentence or two. It is quieter if nobody has to do anything. */
  text: ReactNode
  /** The one button for what is wrong. */
  action?: ReactNode
}

/** The state of each part of something, one below the other. The name of a part leads to it. */
export function Ledger({ label, lines }: { label: string; lines: LedgerLine[] }) {
  return (
    <RowContext value>
      <ul aria-label={label} data-rows className="rows">
        {lines.map(({ mark, title, link, text, action }) => (
          <li key={title} className="grid min-h-13 grid-cols-[8px_1fr] items-center gap-x-4 gap-y-1 py-2.5 md:grid-cols-[8px_92px_1fr_auto]">
            <Mark kind={mark} />
            <Link {...link} className="type-name decoration-bone-3 underline-offset-3 hover:underline">
              {title}
            </Link>
            <p className={`type-sentence min-w-0 break-words max-md:col-start-2 ${['good', 'off', 'none'].includes(mark) ? 'text-bone-3' : 'text-bone-2'}`}>{text}</p>
            {action && <Slot className="flex items-center gap-2 max-md:col-start-2 max-md:mt-1.5">{action}</Slot>}
          </li>
        ))}
      </ul>
    </RowContext>
  )
}
