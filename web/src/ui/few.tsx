import { type ReactNode, useState } from 'react'
import { LinkButton } from './action'
import { number } from './format'

/** How many stand there at first. */
const few = 4

interface FewProps<T> {
  of: T[]
  /** One that is always among them, such as the one that somebody has chosen. */
  keep?: T
  children: (shown: T[]) => ReactNode
}

/** Shows the first of many things, and all of them once somebody wants that. */
export function Few<T>({ of, keep, children }: FewProps<T>) {
  const [all, setAll] = useState(false)
  const shown = all ? of : of.filter((item, index) => index < few || item === keep)
  return (
    <>
      {children(shown)}
      {shown.length < of.length && (
        <p>
          <LinkButton onClick={() => setAll(true)}>Show all {number(of.length)}</LinkButton>
        </p>
      )}
    </>
  )
}
