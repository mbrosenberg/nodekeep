import { type KeyboardEvent, type RefObject, useEffect, useRef } from 'react'

const controls = 'a[href], button, input, select, textarea'

/** What a row can do itself, without what its menus and its details have. */
const controlsOf = (row: Element) => [...row.querySelectorAll<HTMLElement>(controls)].filter((control) => !control.closest('[role=menu]'))

/** The first thing in a row that opens something, or else its box to choose it. */
const firstOf = (row: Element) => {
  const all = controlsOf(row)
  return all.find((control) => !(control instanceof HTMLInputElement)) ?? all[0]
}

const rowsOf = (table: Element) => [...table.querySelectorAll('tr[data-row]')]

/**
 * Makes the rows of a table one stop of the keyboard. The arrows go from row to row, and Tab goes on to
 * the buttons of the row. A space chooses the row if somebody can choose it.
 */
export function useRowKeys(table: RefObject<HTMLTableElement | null>) {
  const current = useRef<Element>(undefined)

  const mark = (row: Element | undefined) => {
    if (!table.current) return
    const rows = rowsOf(table.current)
    current.current = row && rows.includes(row) ? row : rows[0]
    for (const other of rows) for (const control of controlsOf(other)) control.tabIndex = other === current.current ? 0 : -1
  }
  // A new row, or a new button in one, is no stop of its own.
  useEffect(() => mark(current.current))

  const press = (event: KeyboardEvent) => {
    const row = (event.target as Element).closest('tr[data-row]')
    if (!table.current || !row || event.defaultPrevented) return
    if (event.key === ' ') {
      const box = row.querySelector<HTMLInputElement>('input[data-choice]')
      // Only the chevron of the row does nothing else with it that somebody could want.
      const isButton = event.target instanceof HTMLButtonElement && !('opens' in event.target.dataset)
      if (!box || event.target === box || isButton) return
      event.preventDefault()
      box.click()
      return
    }
    const rows = rowsOf(table.current)
    const at = rows.indexOf(row)
    const to = { ArrowDown: Math.min(at + 1, rows.length - 1), ArrowUp: Math.max(at - 1, 0), Home: 0, End: rows.length - 1 }[event.key]
    if (to === undefined || event.target instanceof HTMLSelectElement || isText(event.target)) return
    event.preventDefault()
    const next = rows[to]
    mark(next)
    if (next) firstOf(next)?.focus()
  }

  return { onKeyDown: press, onFocus: (event: { target: Element }) => mark(event.target.closest('tr[data-row]') ?? current.current) }
}

const isText = (target: EventTarget) => target instanceof HTMLTextAreaElement || (target instanceof HTMLInputElement && target.type !== 'checkbox')
