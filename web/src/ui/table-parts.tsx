import { Link, type LinkProps } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { Button, LinkButton, Slot } from './action'
import { number } from './format'
import { Mark, type MarkKind } from './mark'
import { RowContext } from './row-context'

interface FilterRowProps {
  /** Says how much there is, in a sentence. */
  text?: ReactNode
  /** Fields that find something, and choices. */
  children?: ReactNode
  /** What somebody has chosen in the table, with the buttons for all of that. They take the place of the sentence. */
  chosen?: { count: number; onClear: () => void; actions: ReactNode }
}

/** What is above a table: what it shows, and how to see less of it. */
export function FilterRow({ text, children, chosen }: FilterRowProps) {
  const some = chosen !== undefined && chosen.count > 0
  return (
    <div className="flex min-h-9 flex-wrap items-center gap-x-4 gap-y-3 [&>[data-search]]:w-70 [&>[data-search]:first-child]:mr-auto md:[&_input[type=search]]:min-h-8 md:[&_input[type=search]]:py-1 [&>[data-search]]:max-sm:w-full [&>select]:w-auto [&>select]:max-sm:flex-1 [&:has(+[data-rows])]:-mb-1">
      {some ? (
        <RowContext value>
          <Slot className="mr-auto flex flex-wrap items-center gap-2">
            <span className="type-sentence mr-2 font-medium">{number(chosen.count)} chosen</span>
            {chosen.actions}
            <Button word="Clear" onClick={chosen.onClear} />
          </Slot>
        </RowContext>
      ) : (
        text && <p className="type-sentence text-bone-2 mr-auto">{text}</p>
      )}
      {children}
    </div>
  )
}

/** One line for what nobody has to read, such as all that is fine. The link shows it. */
export function FoldLine({ mark, onShow, label, children }: { mark?: MarkKind; onShow: () => void; label: string; children: ReactNode }) {
  return (
    <div className="text-bone-3 flex min-h-9 flex-wrap items-center gap-x-2.5 gap-y-1 py-1.5 pl-5">
      {mark && <Mark kind={mark} />}
      <span className="min-w-0">{children}</span>
      <LinkButton aria-label={label} onClick={onShow}>
        Show
      </LinkButton>
    </div>
  )
}

/** The name of a row that leads to the page of what it is about. */
export function NameLink(link: LinkProps) {
  return <Link {...link} className="type-name decoration-bone-3 underline-offset-3 group-hover/row:underline" />
}
