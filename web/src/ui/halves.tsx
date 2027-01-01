import type { ReactNode } from 'react'

const shares = {
  form: '@min-[1000px]:grid-cols-[minmax(0,640fr)_minmax(0,416fr)]',
  tool: '@min-[1000px]:grid-cols-[minmax(0,448fr)_minmax(0,608fr)]',
}

interface HalvesProps {
  /** A form is the wider part, and a tool such as an editor at its side too. */
  kind: keyof typeof shares
  side: ReactNode
  /** Comes after both where they are below each other, and right below the first one otherwise. */
  foot?: ReactNode
  children: ReactNode
}

/** Two parts next to each other, or below each other where there is no space for that. */
export function Halves({ kind, side, foot, children }: HalvesProps) {
  return (
    <div className="@container">
      <div className={`grid grid-cols-[minmax(0,1fr)] gap-x-16 gap-y-10 ${shares[kind]}`}>
        <div className="flex min-w-0 flex-col gap-10">{children}</div>
        <div className={`flex min-w-0 flex-col gap-10 ${foot ? '@min-[1000px]:row-span-2' : ''}`}>{side}</div>
        {foot && <div className="min-w-0">{foot}</div>}
      </div>
    </div>
  )
}
