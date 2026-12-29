import type { ReactNode } from 'react'

export interface Column {
  title: string
  /** Width on large screens. */
  width?: string
  right?: boolean
}

/** A table on large screens. On small ones, each row turns into a card with labeled values. */
export function Table({ label, columns, children }: { label: string; columns: Column[]; children: ReactNode }) {
  return (
    <table aria-label={label} className="block w-full lg:table lg:table-fixed">
      <thead className="hidden lg:table-header-group">
        <tr>
          {columns.map(({ title, width = '', right }) => (
            <th key={title} scope="col" className={`section-label border-b border-line px-3 py-2.5 first:pl-4 last:pr-4 ${right ? 'text-right' : 'text-left'} ${width}`}>
              {title}
            </th>
          ))}
        </tr>
      </thead>
      <tbody className="grid gap-2.5 p-3 lg:table-row-group">{children}</tbody>
    </table>
  )
}

/**
 * A row. On small screens, its title and status are above a line, and the other
 * values below it in two columns. The line is what the pseudo-element draws.
 */
export function Row({ children }: { children: ReactNode }) {
  return (
    <tr className="group flex flex-wrap items-center gap-x-3 gap-y-2 rounded-xl border border-line bg-surface-2 px-3.5 py-2.5 after:order-2 after:h-px after:basis-full after:bg-line lg:table-row lg:rounded-none lg:border-0 lg:bg-transparent lg:p-0 lg:after:hidden lg:hover:bg-raised/60">
      {children}
    </tr>
  )
}

const places = {
  title: 'order-1 flex-1 basis-0',
  status: 'order-1 shrink-0',
  half: 'order-3 basis-[calc(50%-6px)] self-start',
  wide: 'order-4 basis-full',
}

/**
 * A value. Its place and its label are for small screens: the title and the status
 * share the first line of the card, and wide values take a line of their own at its
 * end.
 */
export function Cell({ label, place = 'half', children }: { label?: string; place?: keyof typeof places; children: ReactNode }) {
  const heading = place === 'title' || place === 'status'
  return (
    <td
      className={`min-w-0 lg:table-cell lg:border-b lg:border-line lg:px-3 lg:py-2.5 lg:align-middle lg:group-last:border-b-0 lg:first:pl-4 lg:last:pr-4 ${places[place]}`}
    >
      {label && <span className={heading ? 'sr-only lg:hidden' : 'mb-0.5 block text-[10px] font-semibold tracking-[0.08em] text-faint uppercase lg:hidden'}>{label}</span>}
      {children}
    </td>
  )
}
