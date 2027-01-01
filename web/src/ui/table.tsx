import { useSearch } from '@tanstack/react-router'
import { type MouseEvent, type ReactNode, type RefCallback, useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from 'react'
import { LinkButton } from './action'
import { CheckBox } from './form'
import { number } from './format'
import { Hint } from './hint'
import { Icon } from './icons'
import { Empty, Waiting } from './parts'
import { RowContext } from './row-context'
import { useRowKeys } from './use-row-keys'
import { useWidth } from './use-width'
import { useShow } from './way-back'

/**
 * The one list of the product. A page says what its columns are and gives the rows. The table does
 * the rest: it drops columns when there is less space, turns each row into a few lines on a phone,
 * sorts, opens a row in place, chooses rows, folds groups, and moves with the arrows of the keyboard.
 *
 *     <Table label="Jobs" columns={columns} rows={jobs} rowKey={(job) => job.name} empty="No jobs yet." />
 *
 * A list in groups has groups in place of rows. Those that are undefined are still on their way. The open row and the order are in the address, as
 * open and sort, so that a link can lead to them.
 */
export interface Column<T> {
  /** What is in its head. The column with the buttons has an empty one. */
  title: string
  /** What its head shows in place of the title, such as the hours of a day. */
  head?: ReactNode
  /** Where a line runs down through all rows, such as the one of now, from 0 to 1. Only the head shows more of it. */
  line?: number
  cell: (row: T) => ReactNode
  /** A column of the second rank is not there if the table has less than 960 px, and one of the third if it has less than 800. */
  rank?: 2 | 3
  /**
   * Where it is once a row is a few lines: the name comes first, with what is at its side. A line is
   * below them, and then all facts are next to each other. By itself, the first column is the name,
   * and another one a fact. One of a lower rank is not there.
   */
  stack?: 'name' | 'side' | 'line' | 'fact' | 'none'
  /** Its share of the width, in px of a wide table. Either all columns have one, or none has. */
  width?: number
  /** Keeps that width where there is less space. */
  keep?: boolean
  align?: 'right'
  /** What its values mean. Its head says that to whoever points at it. */
  hint?: ReactNode
  /** Lets somebody sort by it. */
  order?: (a: T, b: T) => number
}

export interface Group<T> {
  key: string
  title: string
  note?: ReactNode
  /** What it says below the heads of some columns, by their titles. It takes the place of the note. */
  facts?: Record<string, ReactNode>
  /** One without rows only has its title and its note. */
  rows: readonly T[]
  /** Stands in place of the title, for some groups together that nobody has to see one by one. */
  line?: ReactNode
  /** Whether somebody has to open it first. */
  folded?: boolean
}

/** A table has either rows, or groups with rows. They are undefined as long as they are loading. */
export type Rows<T> =
  | { rows: readonly T[] | undefined; groups?: never; onFold?: never }
  | {
      groups: readonly Group<T>[] | undefined
      rows?: never
      /** Folds or unfolds a group, for a page that has it in its address. Otherwise the table does that. */
      onFold?: (group: string) => void
    }

type TableProps<T> = Rows<T> & {
  label: string
  columns: Column<T>[]
  rowKey: (row: T) => string
  /** What to say if there are no rows, and what to do then. */
  empty: ReactNode
  emptyAction?: ReactNode
  /** One line per row, for a list that gets long. */
  compact?: boolean
  /** What a row shows below itself once it is open. The label is the name of what opens. */
  detail?: { of: (row: T) => ReactNode; label: (row: T) => string; can?: (row: T) => boolean }
  /** Lets somebody choose rows, one by one, by group, or all. What they can do with them is in a FilterRow above the table. */
  choice?: { chosen: readonly string[]; onChoose: (keys: string[]) => void; label: (row: T) => string; can?: (row: T) => boolean }
  /** Loads more rows, if there are any. */
  more?: () => void
}

/** How many rows a table shows at first, and how many come with each click. */
const pageLength = 100

type Place = NonNullable<Column<unknown>['stack']>

// A row without much space is a box with lines. An element before it ends the first one.
const places: Record<Place, string> = {
  name: '@max-[640px]:order-1 @max-[640px]:min-w-0 @max-[640px]:flex-1 @max-[640px]:basis-2/5',
  side: '@max-[640px]:order-2 @max-[640px]:max-w-1/2 @max-[640px]:text-right',
  line: '@max-[640px]:order-4 @max-[640px]:mt-1 @max-[640px]:basis-full',
  fact: '@max-[640px]:order-5 @max-[640px]:mt-1.5',
  none: '',
}
/** The only line of a row leaves space for a button next to it. */
const besideButtons = '@max-[640px]:order-4 @max-[640px]:mt-1 @max-[640px]:min-w-0 @max-[640px]:flex-1 @max-[640px]:basis-3/5'
/** From which width on a row is one line. The classes say the same. */
const wide = 640
/** How much space a table needs for its columns of a lower rank. */
const ranked = { 2: 960, 3: 800 }

/** What is at the left of the first column: the chevron of a row that opens, and the box to choose it. */
const opener = 20
const chooserWidth = 28

interface Cell {
  place: Place
  className: string
}

/** The columns that a table has space for, each with where its cells are. */
function columnsIn<T>(columns: Column<T>[], space: number, compact: boolean): (Column<T> & Cell)[] {
  const named = columns.some(({ stack }) => stack === 'name')
  const places_ = columns.map(({ title, rank, stack }, index): Place => stack ?? (title !== '' && index === 0 && !named ? 'name' : rank ? 'none' : 'fact'))
  const isOnly = places_.filter((place) => place === 'line').length === 1
  const hasFacts = columns.some(({ title }, index) => title !== '' && places_[index] === 'fact')
  return columns.flatMap((column, index) => {
    const { title, rank, align } = column
    const place = places_[index] ?? 'fact'
    if (space < wide ? place === 'none' : rank && space < ranked[rank]) return []
    const isButtons = title === ''
    const padding = isButtons ? (compact ? '@min-[640px]:py-1' : '@min-[640px]:py-2') : compact ? '@min-[640px]:pt-2 @min-[640px]:pb-[7px]' : '@min-[640px]:pt-[13px] @min-[640px]:pb-3'
    // The buttons have a line of their own if one of them has a word. Otherwise, they are at the end of the last line.
    const stacked = isButtons ? `${hasFacts || isOnly ? '@max-[640px]:order-6' : '@max-[640px]:order-3'} @max-[640px]:ml-auto @max-[640px]:has-[[data-main]>*]:order-6 @max-[640px]:has-[[data-main]>*]:mt-3 @max-[640px]:has-[[data-main]>*]:basis-full` : place === 'line' && isOnly && !hasFacts ? besideButtons : places[place]
    return { ...column, place, className: `${stacked} ${padding} ${align === 'right' ? '@min-[640px]:text-right' : 'text-left'} ${isButtons ? 'align-top' : 'align-baseline'} @max-[640px]:empty:hidden @min-[640px]:pr-5 @min-[640px]:last:pr-0 font-normal` }
  })
}

export function Table<T>({ label, columns: all, rows, groups, onFold, rowKey, empty, emptyAction, compact = false, detail, choice, more }: TableProps<T>) {
  const [box, space] = useWidth()
  const table = useRef<HTMLTableElement>(null)
  const keys = useRowKeys(table)
  const [length, setLength] = useState(pageLength)
  const [folded, setFolded] = useState<Record<string, boolean>>({})
  const shown = useSearch({ strict: false }) as { open?: unknown; sort?: unknown }
  const show = useShow<{ open?: string; sort?: string }>()
  const open = detail && typeof shown.open === 'string' ? shown.open : undefined
  const sort = typeof shown.sort === 'string' ? shown.sort : undefined

  // The details of another row close above the one that somebody opens, which stays under their finger.
  const held = useRef<{ row: Element; top: number }>(undefined)
  useLayoutEffect(() => {
    if (held.current) window.scrollBy({ top: held.current.row.getBoundingClientRect().top - held.current.top, behavior: 'instant' })
    held.current = undefined
  }, [open])

  useEffect(() => {
    if (open === undefined) return
    const press = (event: KeyboardEvent) => {
      const row = table.current?.querySelector('[data-open]')
      if (event.key !== 'Escape' || event.defaultPrevented || !row) return
      // A menu, a field, and the panel do something else with it.
      if (document.querySelector(':popover-open') || (event.target instanceof Element && event.target.closest('#panel, aside, dialog, input, textarea'))) return
      event.preventDefault()
      // What has the focus goes away with the details.
      if (row.nextElementSibling?.contains(document.activeElement)) row.querySelector<HTMLElement>('[data-opens]')?.focus()
      show({ open: undefined })
    }
    // It comes before the panel, which has the same key.
    document.addEventListener('keydown', press, { capture: true })
    return () => document.removeEventListener('keydown', press, { capture: true })
  }, [open, show])

  const byTitle = all.find(({ title, order }) => order && (sort === title || sort === `-${title}`))
  const turned = sort?.startsWith('-') ? -1 : 1
  const sorted = (list: readonly T[]) => (byTitle?.order ? list.toSorted((a, b) => turned * (byTitle.order?.(a, b) ?? 0)) : list)
  const parts: readonly Group<T>[] = groups ?? [{ key: '', title: '', rows: rows ?? [] }]
  const isLoading = rows === undefined && groups === undefined
  const isFolded = ({ key, folded: first = false }: Group<T>) => (onFold ? first : (folded[key] ?? first))
  const lengthOf = (some: readonly Group<T>[]) => some.reduce((sum, part) => sum + (isFolded(part) ? 0 : part.rows.length), 0)
  const total = lengthOf(parts)
  const fold = (part: Group<T>) => (onFold ? onFold(part.key) : setFolded((folded) => ({ ...folded, [part.key]: !isFolded(part) })))
  const startOf = (at: number) => lengthOf(parts.slice(0, at))
  // The title of a group is there even if its rows come only with the next ones.
  const isLater = (at: number) => startOf(at) >= length
  const isFoldedAt = (at: number) => (parts[at] !== undefined && isFolded(parts[at])) || isLater(at)
  /** Shows at least so many rows, in whole pages. */
  const reach = (rows: number) => setLength((length) => Math.max(length, Math.ceil(rows / pageLength) * pageLength))

  // A link can lead to a row in a folded group, or after many others.
  const home = open === undefined ? undefined : parts.find((part) => part.rows.some((row) => rowKey(row) === open))
  const sight = home && JSON.stringify([open, home.key, sort])
  const [seen, setSeen] = useState<string>()
  if (sight !== seen) {
    setSeen(sight)
    if (home) {
      reach(startOf(parts.indexOf(home)) + sorted(home.rows).findIndex((row) => rowKey(row) === open) + 1)
      if (!onFold && isFolded(home)) fold(home)
    }
  }
  const unfoldInAddress = useEffectEvent(() => {
    if (onFold && home && isFolded(home)) onFold(home.key)
  })
  useEffect(() => unfoldInAddress(), [open, home?.key])

  if (!isLoading && (groups ? groups.length : total) === 0) return <Empty action={emptyAction}>{empty}</Empty>
  // The rows come with the width, so that nobody asks for what a hidden cell would have shown.
  if (space === undefined) return <div ref={box} />

  const columns = columnsIn(all, space, compact)
  const nameAt = columns.findIndex(({ place }) => place === 'name')
  const span = columns.length + (choice ? 1 : 0)
  const shares = columns.reduce((sum, { width = 0 }) => sum + width, 0)
  const kept = columns.reduce((sum, { width = 0, keep }) => sum + (keep ? width : 0), 0)
  const full = Math.min(space, shares)
  const shareOf = (width: number, keep?: boolean) => (keep ? width / full : (width / (shares - kept)) * (1 - kept / full))
  const widthOf = ({ width = 0, keep }: Column<T> = { title: '', cell: () => null }) => shareOf(width, keep) * (space - (choice ? chooserWidth : 0))
  // What belongs to a row begins below its name.
  const before = columns.slice(0, Math.max(nameAt, 0))
  const isBelowName = space >= ranked[2] && before.length > 0 && shares > 0
  const indent = (choice ? chooserWidth : 0) + (isBelowName ? before.reduce((sum, { width = 0, keep }) => sum + shareOf(width, keep), 0) * (space - (choice ? chooserWidth : 0)) : opener)
  const lined = columns.findIndex(({ line }) => line !== undefined)
  const shareUntil = (at: number) => columns.slice(0, at).reduce((sum, { width = 0, keep }) => sum + shareOf(width, keep), 0) * 100
  const hasHead = columns.some((column) => column.head)
  const isChosen = (key: string) => choice?.chosen.includes(key) ?? false
  const chooser = (label: string, rows: readonly T[], beside?: ReactNode) => {
    if (!choice) return null
    const free = rows.filter((row) => choice.can?.(row) ?? true).map(rowKey)
    const count = free.filter(isChosen).length
    if (free.length === 0) return null
    return <CheckBox label={label} className={beside ? '@max-[640px]:h-11' : ''} checked={count === free.length} some={count > 0 && count < free.length} onChange={(on) => choice.onChoose([...choice.chosen.filter((key) => !free.includes(key)), ...(on ? free : [])])}>{beside}</CheckBox>
  }
  const chooseAll = chooser('Choose all', parts.flatMap((part) => part.rows), <span aria-hidden="true" className="@min-[640px]:hidden">All</span>)
  let left = length
  // Groups without open rows are lines next to each other.
  const hasSpace = (at: number) => (parts[at]?.rows.length ?? 0) > 0 && !isFoldedAt(at)

  const isApart = (at: number) => hasSpace(at - 1) || parts[at - 1]?.line !== undefined

  const showMore = () => {
    reach(length + pageLength)
    if (length + pageLength > total) more?.()
  }
  const toggle = (key: string, row: Element | null) => {
    if (row && key !== open) held.current = { row, top: row.getBoundingClientRect().top }
    show({ open: key === open ? undefined : key })
  }

  const rowsOf = (part: Group<T>) => {
    const some = sorted(part.rows).slice(0, left)
    left -= some.length
    return some.map((row, index) => {
      const key = rowKey(row)
      const canOpen = detail !== undefined && (detail.can?.(row) ?? true)
      const isOpen = canOpen && key === open
      const before = some[index - 1]
      const hasLine = index > 0 && !(before !== undefined && open !== undefined && rowKey(before) === open)
      const ground = isOpen || isChosen(key) ? 'bg-ground-2 shadow-[-12px_0_0_var(--color-ground-2),12px_0_0_var(--color-ground-2)]' : 'hover:bg-ground-2 hover:shadow-[-12px_0_0_var(--color-ground-2),12px_0_0_var(--color-ground-2)]'
      const press = (event: MouseEvent<HTMLElement>) => {
        if ((event.target as Element).closest('a, button, input, label, select, [role=menu]') || window.getSelection()?.type === 'Range') return
        toggle(key, event.currentTarget)
      }
      return [
        <tr
          key={key}
          ref={isOpen ? arrive : undefined}
          data-row
          data-open={isOpen || undefined}
          onClick={canOpen ? press : undefined}
          className={`group/row has-data-receipt:animate-changed relative scroll-mt-24 transition-colors duration-80 ${ground} ${canOpen ? 'cursor-pointer' : ''} ${detail ? (choice ? '@max-[640px]:pl-13' : '@max-[640px]:pl-5') : choice ? '@max-[640px]:pl-9' : ''} ${isOpen && (index > 0 || part.title === '') ? '[&>*]:border-rule-2 [&>*]:border-t @max-[640px]:[&>*]:border-t-0 @max-[640px]:border-rule-2 @max-[640px]:border-t' : hasLine ? '[&>*]:border-rule-1 [&>*]:border-t @max-[640px]:[&>*]:border-t-0 @max-[640px]:border-rule-1 @max-[640px]:border-t' : ''} @max-[640px]:flex @max-[640px]:flex-wrap @max-[640px]:items-baseline @max-[640px]:gap-x-4 @max-[640px]:py-4 @max-[640px]:before:order-3 @max-[640px]:before:basis-full @max-[640px]:before:content-['']`}
        >
          {choice && (
            <td className={`w-7 align-top ${compact ? '@min-[640px]:pt-2.5' : '@min-[640px]:pt-[15px]'} @max-[640px]:absolute @max-[640px]:top-4 ${detail ? '@max-[640px]:left-5' : '@max-[640px]:left-0'}`}>
              {(choice.can?.(row) ?? true) && <CheckBox choice label={`Choose ${choice.label(row)}`} checked={isChosen(key)} onChange={(on) => choice.onChoose(on ? [...choice.chosen, key] : choice.chosen.filter((other) => other !== key))} />}
            </td>
          )}
          {columns.map((column, at) => {
            const Cell = at === nameAt ? 'th' : 'td'
            return (
              <Cell key={column.title} scope={at === nameAt ? 'row' : undefined} className={`${column.className} ${detail && at === 0 ? '@min-[640px]:pl-5' : ''}`}>
                {canOpen && at === 0 && (
                  <button type="button" data-opens aria-expanded={isOpen} aria-label={detail.label(row)} onClick={({ currentTarget }) => toggle(key, currentTarget.closest('tr'))} className={`text-bone-3 group-hover/row:text-bone-1 absolute -left-1 flex h-5 w-5 items-center justify-center target rounded-sm @max-[640px]:top-4 ${choice ? '@min-[640px]:left-6' : ''} ${compact ? '@min-[640px]:top-2' : '@min-[640px]:top-[13px]'}`}>
                    <Icon name="chevron" size={12} className={`transition-transform duration-200 ${isOpen ? 'rotate-90' : ''}`} />
                  </button>
                )}
                {column.cell(row)}
              </Cell>
            )
          })}
        </tr>,
        canOpen && (
          <Detail key={`${key} detail`} open={isOpen} replaced={open !== undefined} span={span} indent={indent}>
            {() => detail.of(row)}
          </Detail>
        ),
      ]
    })
  }

  return (
    <RowContext value>
      <div ref={box} data-rows className="@container relative min-w-0 [main>&]:mt-2">
        {lined >= 0 && space >= wide && (
          // The space between two columns belongs to the one before.
          <span aria-hidden="true" data-line className="bg-ice pointer-events-none absolute inset-y-0 z-[5] w-px" style={{ left: `calc(${shareUntil(lined)}% + (${shareUntil(lined + 1) - shareUntil(lined)}% - 20px) * ${columns[lined]?.line})` }} />
        )}
        <table ref={table} aria-label={label} aria-busy={isLoading || undefined} {...keys} className={`border-rule-1 w-full border-separate border-spacing-0 border-b @max-[640px]:block ${shares > 0 ? 'table-fixed' : ''}`}>
          <thead className={choice ? '@max-[640px]:block' : '@max-[640px]:hidden'}>
            <tr className="type-small text-bone-3 @max-[640px]:block">
              {choice && (
                <th scope="col" className={`${head} w-7 text-left align-middle @max-[640px]:static @max-[640px]:block @max-[640px]:h-auto @max-[640px]:w-full`}>
                  {chooseAll}
                </th>
              )}
              {columns.map(({ title, head: shown, width, keep, align, order, hint }) => (
                <th key={title} scope="col" style={width ? { width: `${shareOf(width, keep) * 100}%` } : undefined} aria-sort={sort === title && order ? 'ascending' : sort === `-${title}` && order ? 'descending' : undefined} className={`${head} ${hasHead ? 'pb-[7px] align-bottom' : 'align-middle'} ${choice ? '@max-[640px]:hidden' : ''} ${align === 'right' ? 'text-right' : 'text-left'} pr-5 last:pr-0`}>
                  {title === '' ? (
                    <span className="sr-only">Actions</span>
                  ) : order ? (
                    <button type="button" onClick={() => show({ sort: sort === title ? `-${title}` : title })} className="hover:text-bone-1 inline-flex items-center gap-1">
                      {title}
                      {byTitle?.title === title && <Icon name="chevron" size={10} className={turned < 0 ? 'rotate-90' : '-rotate-90'} />}
                    </button>
                  ) : hint ? (
                    <Hint text={hint}>{title}</Hint>
                  ) : shown ? (
                    <>
                      <span className="sr-only">{title}</span>
                      {shown}
                    </>
                  ) : (
                    title
                  )}
                </th>
              ))}
            </tr>
          </thead>
          {isLoading ? (
            <tbody className="@max-[640px]:block">
              <tr className="@max-[640px]:block">
                <td colSpan={span} className="py-3 @max-[640px]:block">
                  <Waiting />
                </td>
              </tr>
            </tbody>
          ) : (
            parts.map((part, index) => {
              if (part.title === '') return <tbody key={part.key} className="@max-[640px]:block">{rowsOf(part)}</tbody>
              if (part.line) {
                return (
                  <tbody key={part.key} className="@max-[640px]:block">
                    <tr className="@max-[640px]:block">
                      <td colSpan={span} className={`@max-[640px]:block ${isApart(index) ? 'pt-6' : ''}`}>
                        <div className={`border-rule-2 border-b py-2 ${isApart(index) ? 'border-t' : ''}`}>{part.line}</div>
                      </td>
                    </tr>
                  </tbody>
                )
              }
              const hides = isFoldedAt(index)
              const toggleGroup = () => {
                if (isLater(index)) reach(startOf(index) + 1)
                if (isLater(index) && !isFolded(part)) return
                // Whoever folds a group does not look at the row in it any more.
                if (!hides && part === home) show({ open: undefined })
                fold(part)
              }
              const title = (
                <>
                  <span className="font-semibold" style={part.facts && space >= wide ? { width: widthOf(columns[0]) - opener - 8 } : undefined}>{part.title}</span>
                  {part.facts &&
                    columns.slice(1).map((column) => (
                      <span key={column.title} className="type-small text-bone-3 empty:@max-[640px]:hidden" style={space >= wide ? { width: widthOf(column) - 8 } : undefined}>
                        {part.facts?.[column.title]}
                      </span>
                    ))}
                  {part.note !== undefined && <span className="type-small text-bone-3">{part.note}</span>}
                </>
              )
              return (
                <tbody key={part.key} className={`@max-[640px]:block ${hides || index === parts.length - 1 ? '' : ending}`}>
                  <tr className="@max-[640px]:block">
                    <th scope="rowgroup" colSpan={span} className={`text-left font-normal @max-[640px]:block ${isApart(index) ? 'pt-6' : ''}`}>
                      <div className="border-rule-2 flex min-h-9 items-center border-b max-md:min-h-11">
                        {choice && <span className="flex w-7 flex-none">{chooser(`Choose all of ${part.title}`, part.rows)}</span>}
                        {part.rows.length === 0 ? (
                          <span className="flex flex-wrap items-center gap-x-2 py-1.5 pl-5">{title}</span>
                        ) : (
                          <button type="button" aria-expanded={!hides} onClick={toggleGroup} className="group/fold flex min-h-9 flex-1 flex-wrap max-md:min-h-11 items-center gap-x-2 py-1.5 text-left -outline-offset-2!">
                            <Icon name="chevron" size={12} className={`text-bone-3 group-hover/fold:text-bone-1 ${hides ? '' : 'rotate-90'}`} />
                            {title}
                          </button>
                        )}
                      </div>
                    </th>
                  </tr>
                  {!hides && rowsOf(part)}
                </tbody>
              )
            })
          )}
        </table>
        {(total > length || more) && !isLoading && (
          <p className="py-3">
            <LinkButton onClick={showMore}>{total > length ? `Show ${number(Math.min(pageLength, total - length))} more of ${number(total)}` : `Show ${pageLength} more`}</LinkButton>
          </p>
        )}
      </div>
    </RowContext>
  )
}

// It stays below the bar at the top, which only a wide window has. In an open row, it scrolls away with it.
const head = 'bg-ground-1 in-[[data-detail]]:static in-[[data-detail]]:bg-transparent sticky top-0 md:top-12 z-10 h-8 font-normal shadow-[inset_0_-1px_0_var(--color-rule-1)]'

/** The line below the last row of a group. */
const ending = '[&>tr:last-child>*]:border-rule-1 @min-[640px]:[&>tr:last-child>*]:border-b @max-[640px]:[&>tr:last-child]:border-rule-1 @max-[640px]:[&>tr:last-child]:border-b'

/** A link can lead to a row that comes only once the list is there. */
const arrive: RefCallback<HTMLElement> = (row) => {
  const place = row?.getBoundingClientRect()
  if (place && (place.top < 0 || place.bottom > window.innerHeight)) row?.scrollIntoView({ block: 'start' })
}

/** What belongs to an open row. It is there until it has closed, but makes room at once for that of another row. */
function Detail({ open, replaced, span, indent, children }: { open: boolean; replaced: boolean; span: number; indent: number; children: () => ReactNode }) {
  const [isThere, setThere] = useState(open)
  if (open && !isThere) setThere(true)
  if (!open && isThere && replaced) setThere(false)
  if (!isThere) return null
  return (
    <tr className="@max-[640px]:block">
      <td colSpan={span} className="bg-ground-2 border-rule-2 border-b shadow-[-12px_0_0_var(--color-ground-2),12px_0_0_var(--color-ground-2)] @max-[640px]:block">
        <div onTransitionEnd={({ target, currentTarget }) => target === currentTarget && !open && setThere(false)} className={`grid transition-[grid-template-rows] duration-200 ease-[cubic-bezier(.2,.8,.2,1)] ${open ? 'grid-rows-[1fr] starting:grid-rows-[0fr]' : 'grid-rows-[0fr]'}`}>
          {/* Nothing can scroll it while it opens, so that what is in it stays where somebody clicks. */}
          <div className="border-rule-1 min-h-0 overflow-clip border-t" inert={!open}>
            <div data-detail className="flex flex-col gap-5 pr-6 pb-6 [--label:120px] @max-[640px]:pr-0" style={{ paddingLeft: indent }}>{children()}</div>
          </div>
        </div>
      </td>
    </tr>
  )
}
