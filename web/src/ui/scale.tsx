import { sum } from './format'
import { placeLabels, widthOfText } from './place-labels'
import { useWidth } from './use-width'

export interface Segment {
  /** What it is, above it. */
  title?: string
  size: number
  /** What is written in it, if it has space for that. */
  text?: string
  /** The class of its color. */
  bg: string
  /** Whether the button that the page is for changes it. */
  takes?: boolean
}

interface ScaleProps {
  /** All that it shows, for people who cannot see it. */
  label: string
  total: number
  segments: Segment[]
  /** Names of parts of the scale, such as "High", with the color and the value where each ends. */
  bands?: { title: string; bg: string; to: number }[]
  /** Whether it is on a small plate. */
  small?: boolean
}

/** How high a name above the scale is with its space. */
const row = 18
const [short, long] = [5, 25]

// Whoever is about to press the button sees what it changes.
const dimmed = '[main:has([data-takes]_:is(button:hover,button:focus-visible))_&]:opacity-35'

/** A bar on a ruler, with the parts of something one after the other. What is left of it is empty. */
export function Scale({ label, total, segments, bands = [], small }: ScaleProps) {
  const [box, width = 0] = useWidth()
  const shown = segments.filter(({ size }) => size > 0).map((segment, index, all) => ({ ...segment, index, from: sum(all.slice(0, index).map(({ size }) => size)) }))
  const pixels = (value: number) => (value / total) * width
  const percent = (value: number) => `${(value / total) * 100}%`
  const named = shown.flatMap((segment) => (segment.title ? [{ segment, title: segment.title, from: pixels(segment.from) + (segment.index > 0 ? 2 : 0), to: pixels(segment.from + segment.size) }] : []))
  const places = placeLabels(named.map(({ title, from, to }) => ({ from, to, width: widthOfText(title) })), width)
  const isPlaced = places.every((place) => place !== undefined)
  const levels = isPlaced ? Math.max(0, ...places.map((place) => (place?.level ?? 0) + 1)) : 0
  const above = levels * row
  const ticks = Array.from({ length: Math.floor(total / short) + 1 }, (_, index) => index * short)
  if (ticks.at(-1) !== total) ticks.push(total)
  // The last number matters more than the one right before it.
  const hasNumber = (tick: number) => tick === total || (tick % long === 0 && pixels(total - tick) > 30)
  return (
    <div role="img" aria-label={label} className="min-w-0">
      <div ref={box} style={{ height: above && above + 4 }} className="relative">
        {isPlaced &&
          named.map(({ title }, index) => {
            const place = places[index]
            if (!place) return null
            const top = above - (place.level + 1) * row
            return (
              <span key={title} className="type-small text-bone-2 absolute whitespace-nowrap" style={place.line === place.left ? { top, left: place.left } : { top, right: width - place.right }}>
                {title}
                {place.level > 0 && <span className={`bg-edge absolute top-[17px] w-px ${place.line === place.left ? 'left-0' : 'right-0'}`} style={{ height: place.level * row + 2 }} />}
              </span>
            )
          })}
      </div>
      <div className={`bg-ground-3 relative ${small ? 'h-6' : 'h-9'}`}>
        {shown.map(({ index, from, size, text, bg, takes }) => (
          <div key={index} className={`absolute inset-y-0 transition-[left,width,opacity] duration-[600ms,600ms,160ms] motion-reduce:transition-none ${index > 0 ? 'border-ground-0 border-l-2' : ''} ${takes ? dimmed : ''}`} style={{ left: percent(from), width: percent(size) }}>
            <div className={`size-full overflow-hidden ${bg}`}>
              {text && pixels(size) > widthOfText(text) + 16 && <span className={`text-ground-0 type-small flex h-full items-center pl-2.5 font-semibold whitespace-nowrap`}>{text}</span>}
            </div>
          </div>
        ))}
      </div>
      <div className="relative mt-1 h-7">
        {ticks.map((tick) => (
          <span key={tick} className={`absolute top-0 ${tick === total ? 'right-0' : ''}`} style={tick === total ? undefined : { left: percent(tick) }}>
            <span className={`bg-edge block w-px ${hasNumber(tick) ? 'h-2' : 'h-1'}`} />
            {hasNumber(tick) && <span className={`type-small text-bone-3 absolute top-2.5 ${tick === 0 ? 'left-0' : tick === total ? 'right-0' : '-translate-x-1/2'}`}>{tick}</span>}
          </span>
        ))}
      </div>
      {bands.length > 0 && (
        <div className="type-small text-bone-3 mt-1.5 flex gap-0.5">
          {bands.map(({ title, bg, to }, index) => (
            <span key={title} style={{ flexGrow: to - (bands[index - 1]?.to ?? 0) }} className="basis-0">
              <span className={`block h-0.5 ${bg}`} />
              <span className="block pt-1.5">{title}</span>
            </span>
          ))}
        </div>
      )}
      {/* Without the space above the scale, the names stand below it. */}
      {!isPlaced && width > 0 && (
        <ul className="type-small text-bone-2 mt-4 mb-5 flex flex-col gap-1.5">
          {named.map(({ title, segment }) => (
            <li key={title} className="flex items-center gap-2">
              <span className={`size-2 flex-none ${segment.bg}`} />
              {title}
              <span className="text-bone-3 ml-auto">{segment.text ?? segment.size}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
