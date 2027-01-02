import type { ReactNode } from 'react'

/** A number that matters in such a fact, or in a sentence. */
export const Strong = ({ children }: { children: ReactNode }) => <strong className="text-bone-1 font-semibold">{children}</strong>

/** The end of a plate: short facts next to each other, and a sentence at their side. */
export function Strip({ facts = [], note }: { facts?: ReactNode[]; note?: ReactNode }) {
  const shown = facts.filter(Boolean)
  if (shown.length === 0 && !note) return null
  return (
    <div className="border-rule-1 text-bone-2 flex min-h-[50px] flex-wrap items-center justify-between gap-x-8 gap-y-2 mt-5 border-t py-3.5 @min-[640px]:mt-6">
      {/* Each fact has a line in front of it. The list cuts off the one at the start of a row. */}
      <ul className="flex flex-wrap gap-y-1 @max-[640px]:flex-col @min-[640px]:-ml-[15px] @min-[640px]:[clip-path:inset(0_0_0_1px)] @min-[640px]:[&>li]:border-rule-2 @min-[640px]:[&>li]:border-l @min-[640px]:[&>li]:px-3.5">
        {shown.map((fact, index) => (
          <li key={index}>{fact}</li>
        ))}
      </ul>
      {note && <p className="min-w-0">{note}</p>}
    </div>
  )
}
