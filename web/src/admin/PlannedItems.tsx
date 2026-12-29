import { Pill } from '../components/ui'

export interface PlannedItem {
  title: string
  detail: string
  milestone: string
}

/** Cards for what Nodekeep cannot do yet. */
export function PlannedItems({ items }: { items: PlannedItem[] }) {
  return (
    <ul className="grid gap-2.5 md:grid-cols-[repeat(auto-fit,minmax(240px,1fr))] lg:gap-4">
      {items.map((item) => (
        <li key={item.title} className="rounded-xl border border-line bg-surface-2 p-4">
          <div className="mb-1.5 flex items-center justify-between gap-2">
            <h2 className="font-semibold">{item.title}</h2>
            <Pill tone="muted">Planned · {item.milestone}</Pill>
          </div>
          <p className="text-[13px] text-muted">{item.detail}</p>
        </li>
      ))}
    </ul>
  )
}

/** The end of a page that does not do everything yet. */
export function PlannedSection({ items }: { items: PlannedItem[] }) {
  return (
    <>
      <h2 className="section-label mt-6 mb-1">Not available yet</h2>
      <p className="mb-3 text-[13px] text-muted">Nodekeep does not check or manage any of this yet.</p>
      <PlannedItems items={items} />
    </>
  )
}
