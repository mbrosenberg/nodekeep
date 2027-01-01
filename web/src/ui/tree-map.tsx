import { Link, type LinkProps } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { sum } from './format'
import { fieldsOf } from './tree-map-fields'
import { useWidth } from './use-width'

export interface TreeMapField {
  id: string
  link: LinkProps
  size: number
  title: string
  /** What kind of thing it is. */
  text: string
  /** What there is to know about it, if it has space for that. */
  note: string
  value: ReactNode
}

interface TreeMapProps {
  label: string
  fields: TreeMapField[]
  /** What is not worth a field of its own, in a narrow one at the end. */
  rest?: ReactNode
}

/** How high the map is at least, and how much space the smallest field needs, which a phone makes narrow. */
const usual = 340
const smallest = { wide: 132 * 96, narrow: 100 * 170 }
const restWidth = 112

/** Shows things as fields of an area, the larger ones first. Each leads to its page. */
export function TreeMap({ label, fields, rest }: TreeMapProps) {
  const [box, space = 0] = useWidth()
  const isWide = space >= 640
  const width = Math.max(1, isWide && rest ? space - restWidth - 2 : space)
  const needed = isWide ? smallest.wide : smallest.narrow
  const height = Math.max(usual, (fields.length * needed * 1.3) / width)
  // All of them have to be read, however small their share is.
  const least = Math.min(1 / fields.length, needed / (width * height)) * sum(fields.map(({ size }) => size))
  return (
    <div ref={box} data-rows className={`flex gap-0.5 pt-px ${isWide ? '' : 'flex-col'}`}>
      <ul aria-label={label} className="relative flex-none" style={{ width, height }}>
        {space > 0 &&
          fieldsOf(fields.map((field) => ({ ...field, size: Math.max(least, field.size) })), width, height).map(({ item, ...field }) => (
            <li key={item.id} className="absolute pr-0.5 pb-0.5" style={{ left: field.left, top: field.top, width: field.width, height: field.height }}>
              <Link {...item.link} className="bg-ground-2 hover:bg-ground-3 flex size-full flex-col justify-between overflow-hidden px-4 py-3">
                <span className="min-w-0">
                  <span className="type-name block truncate">{item.title}</span>
                  <span className="type-small text-bone-3 block truncate">{item.text}</span>
                </span>
                <span className="min-w-0">
                  {field.height > 130 && <span className="type-small text-bone-3 line-clamp-2">{item.note}</span>}
                  {item.value}
                </span>
              </Link>
            </li>
          ))}
      </ul>
      {rest && (
        <div className={`bg-ground-2 flex justify-between px-4 py-3 ${isWide ? 'mb-0.5 flex-col items-start' : 'items-center'}`} style={isWide ? { width: restWidth } : undefined}>
          {rest}
        </div>
      )}
    </div>
  )
}
