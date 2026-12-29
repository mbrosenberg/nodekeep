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

export function Row({ children }: { children: ReactNode }) {
  return (
    <tr className="group grid grid-cols-2 gap-x-3.5 gap-y-2.5 rounded-xl border border-line bg-surface-2 p-3.5 lg:table-row lg:rounded-none lg:border-0 lg:bg-transparent lg:p-0 lg:hover:bg-raised/60">
      {children}
    </tr>
  )
}

/** A value. The label is for small screens, on which wide values take a line of their own. */
export function Cell({ label, wide, children }: { label?: string; wide?: boolean; children: ReactNode }) {
  return (
    <td
      className={`min-w-0 lg:table-cell lg:border-b lg:border-line lg:px-3 lg:py-2.5 lg:align-middle lg:group-last:border-b-0 lg:first:pl-4 lg:last:pr-4 ${
        wide ? 'col-span-2 lg:col-span-1' : ''
      }`}
    >
      {label && <span className="mb-1 block text-[10px] font-semibold tracking-[0.08em] text-faint uppercase lg:hidden">{label}</span>}
      {children}
    </td>
  )
}
