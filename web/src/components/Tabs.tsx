import { useId, useRef, type KeyboardEvent, type ReactNode } from 'react'

export interface Tab<T extends string> {
  value: T
  label: string
  /** A number next to the label. */
  badge?: ReactNode
}

interface Props<T extends string> {
  label: string
  tabs: Tab<T>[]
  value: T
  onChange: (value: T) => void
  /** Content of the selected tab. */
  children: ReactNode
}

/** Parts of a page, of which one is visible. The arrow keys move between them. */
export function Tabs<T extends string>({ label, tabs, value, onChange, children }: Props<T>) {
  const id = useId()
  const list = useRef<HTMLDivElement>(null)

  const move = (event: KeyboardEvent) => {
    const current = tabs.findIndex((tab) => tab.value === value)
    const next = { ArrowRight: (current + 1) % tabs.length, ArrowLeft: (current + tabs.length - 1) % tabs.length, Home: 0, End: tabs.length - 1 }[event.key]
    const tab = next === undefined ? undefined : tabs[next]
    if (next === undefined || !tab) return
    event.preventDefault()
    onChange(tab.value)
    list.current?.querySelectorAll<HTMLElement>('[role="tab"]')[next]?.focus()
  }

  return (
    <>
      <div ref={list} role="tablist" aria-label={label} onKeyDown={move} className="scroll-row mb-4 gap-1 border-b border-line">
        {tabs.map((tab) => {
          const selected = tab.value === value
          return (
            <button
              key={tab.value}
              type="button"
              role="tab"
              id={`${id}-${tab.value}`}
              aria-selected={selected}
              aria-controls={selected ? `${id}-panel` : undefined}
              tabIndex={selected ? 0 : -1}
              onClick={() => onChange(tab.value)}
              className={`inline-flex min-h-[44px] flex-1 shrink-0 items-center justify-center gap-2 border-b-2 px-3 text-[13.5px] font-semibold whitespace-nowrap -outline-offset-2 lg:min-h-[38px] lg:flex-none lg:px-4 ${
                selected ? 'border-mint text-ink' : 'border-transparent text-muted hover:text-ink'
              }`}
            >
              {tab.label}
              {tab.badge}
            </button>
          )
        })}
      </div>
      <div role="tabpanel" id={`${id}-panel`} aria-labelledby={`${id}-${value}`}>
        {children}
      </div>
    </>
  )
}
