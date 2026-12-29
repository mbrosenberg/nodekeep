import type { ReactNode } from 'react'
import { Notice } from '../components/ui'
import { timeOfDay } from '../lib/format'
import { useStaleSince } from '../lib/useStaleSince'

function StaleNotice() {
  const staleSince = useStaleSince()
  if (staleSince === null) return null
  return <Notice tone="warn">The host stopped reporting. This page shows its state at {timeOfDay(staleSince)}.</Notice>
}

interface Props {
  title: string
  /** Facts about the whole view, next to its title. */
  meta?: ReactNode
  /** The actions of the whole view, and its filter. */
  actions?: ReactNode
  children: ReactNode
}

/** A view of the administration area: its title and actions above a line, and its content with room around it. */
export function Page({ title, meta, actions, children }: Props) {
  return (
    <>
      <header className="flex flex-wrap items-center gap-x-3 gap-y-3 border-b border-line/60 px-4 py-3.5 lg:min-h-[68px] lg:px-10">
        <h1 className="text-[19px] leading-6 font-semibold tracking-[-0.02em] whitespace-nowrap">{title}</h1>
        {meta && <div className="flex min-w-0 flex-wrap items-center gap-2 lg:ml-2">{meta}</div>}
        {actions && <div className="flex w-full min-w-0 flex-wrap items-center gap-2 sm:ml-auto sm:w-auto">{actions}</div>}
      </header>
      <div className="px-4 pt-5 pb-10 lg:px-10 lg:pt-7">
        <StaleNotice />
        {children}
      </div>
    </>
  )
}

/** A group of cards under a heading of its own. */
export function Section({ title, note, children }: { title: string; note?: ReactNode; children: ReactNode }) {
  return (
    <section aria-label={title} className="mt-7 first:mt-0">
      <div className="mb-3 flex min-h-[30px] flex-wrap items-center gap-x-2.5 gap-y-2">
        <h2 className="text-[13.5px] font-semibold tracking-[-0.005em]">{title}</h2>
        {note && <span className="text-[12.5px] text-faint">{note}</span>}
      </div>
      {children}
    </section>
  )
}
