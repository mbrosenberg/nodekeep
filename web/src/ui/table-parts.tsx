import { Link, type LinkProps } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { Button, Slot } from './action'
import { number } from './format'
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
    <div className="flex min-h-9 flex-wrap items-center gap-x-4 gap-y-3 [&>[data-search]]:w-60 min-[1360px]:[&>[data-search]]:w-70 [&>[data-search]:first-child]:mr-auto md:[&_input[type=search]]:min-h-8 md:[&_input[type=search]]:py-1 md:[&>select]:min-h-8 md:[&>select]:py-1 [&>[data-search]]:max-sm:w-full [&>select]:w-auto [&>select]:max-sm:flex-1 [&:has(+[data-rows])]:-mb-1">
      {some ? (
        <RowContext value>
          <Slot className="mr-auto flex flex-wrap items-center gap-2">
            <Chosen count={chosen.count} onClear={chosen.onClear}>
              {chosen.actions}
            </Chosen>
          </Slot>
        </RowContext>
      ) : (
        text && <p className="type-sentence text-bone-2 mr-auto">{text}</p>
      )}
      {children}
    </div>
  )
}

/** How many rows somebody has chosen, and what they can do with all of them. */
export function Chosen({ count, onClear, children }: { count: number; onClear: () => void; children: ReactNode }) {
  return (
    <>
      <span className="type-sentence text-bone-2 mr-1">{number(count)} chosen</span>
      {children}
      <Button word="Clear" onClick={onClear} />
    </>
  )
}

/** The name of a row that leads to the page of what it is about. */
export function NameLink(link: LinkProps) {
  return <Link {...link} className="type-name decoration-bone-3 underline-offset-3 group-hover/row:underline" />
}
