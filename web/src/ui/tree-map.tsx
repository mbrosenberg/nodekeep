import { fieldsOf } from './tree-map-fields'

interface TreeMapField {
  id: string
  size: number
  title: string
  text: string
  value: number
  /** All of it, for people who cannot see the map. */
  label: string
  look: { text: string; field: string }
}

interface TreeMapProps {
  label: string
  /** About how wide it is for a height of one, so that the fields are as square as possible. */
  shape: number
  fields: TreeMapField[]
  chosen: string
  onChoose: (id: string) => void
}

/** Shows items as fields of an area, the larger ones first. One of them is always chosen. */
export function TreeMap({ label, shape, fields, chosen, onChoose }: TreeMapProps) {
  return (
    <ul aria-label={label} className="relative min-h-130 min-w-0 flex-[7_1_460px] max-md:basis-full">
      {fieldsOf(fields, shape, 1).map(({ item, left, top, width, height }) => (
        <li key={item.id} className="absolute p-0.5" style={{ left: `${(100 * left) / shape}%`, top: `${100 * top}%`, width: `${(100 * width) / shape}%`, height: `${100 * height}%` }}>
          <button
            type="button"
            aria-pressed={item.id === chosen}
            aria-label={item.label}
            title={item.title}
            onClick={() => onChoose(item.id)}
            className={`${item.look.field} border-line aria-pressed:border-primary hover:border-muted flex size-full flex-col justify-between overflow-hidden rounded-[7px] border px-2.5 py-2 text-left`}
          >
            <span className="w-full min-w-0">
              <span className="block truncate font-semibold">{item.title}</span>
              <span className="block truncate text-xs">{item.text}</span>
            </span>
            <span className={`font-sans text-xl leading-none font-semibold ${item.look.text}`}>{item.value}</span>
          </button>
        </li>
      ))}
    </ul>
  )
}
