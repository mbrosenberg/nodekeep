import { fieldsOf } from './tree-map-fields'

interface TreeMapField {
  id: string
  size: number
  title: string
  text: string
  value: number
  /** All of it, for people who cannot see the map. */
  label: string
  /** The color of the value. */
  color: string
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
    <ul aria-label={label} className="plate relative min-h-130 min-w-0 flex-[7_1_460px] max-md:basis-full">
      {fieldsOf(fields, shape, 1).map(({ item, left, top, width, height }) => (
        <li key={item.id} className="absolute p-0.5" style={{ left: `${(100 * left) / shape}%`, top: `${100 * top}%`, width: `${(100 * width) / shape}%`, height: `${100 * height}%` }}>
          <button
            type="button"
            aria-pressed={item.id === chosen}
            aria-label={item.label}
            title={item.title}
            onClick={() => onChoose(item.id)}
            className="bg-ground-2 border-rule-1 aria-pressed:bg-ground-3 aria-pressed:border-bone-1 hover:border-edge flex size-full flex-col justify-between overflow-hidden rounded-md border px-2.5 py-2 text-left"
          >
            <span className="w-full min-w-0">
              <span className="type-name block truncate">{item.title}</span>
              <span className="type-small text-bone-3 block truncate">{item.text}</span>
            </span>
            <span className={`type-figure-small ${item.color}`}>{item.value}</span>
          </button>
        </li>
      ))}
    </ul>
  )
}
