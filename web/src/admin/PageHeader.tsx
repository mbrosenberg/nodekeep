import type { ReactNode } from 'react'

export function PageHeader({ title, actions, children }: { title: string; actions?: ReactNode; children: ReactNode }) {
  return (
    <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
      <div className="min-w-0">
        <h1 className="text-[21px] leading-tight font-bold tracking-[-0.02em]">{title}</h1>
        <p className="mt-1 text-[13px] text-muted">{children}</p>
      </div>
      {actions}
    </div>
  )
}
