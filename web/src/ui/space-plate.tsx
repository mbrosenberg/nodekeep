import { useState } from 'react'
import { exactBytes, sum, inUnit } from './format'
import { Icon } from './icons'
import { ticksOf } from './space-scale'
import { useWidth } from './use-width'

/** What a clean-up takes away, such as "9 old versions". */
export interface Gone {
  title: string
  size: number
}

interface SpacePlateProps {
  /** What the space is for, such as "Images". */
  title: string
  /** How much there is now. */
  size: number
  /** Names what stays, such as "18 images". */
  stays: string
  gone: Gone[]
  /** Where the scale ends. Without it, it ends at the size, and stays there when that gets smaller. */
  limit?: number
}

/** How wide a letter of the small text is, about. */
const letter = 6.4

// Whoever is about to press the button sees what it takes.
const dimmed = '[main:has([data-frees]_:is(button:hover,button:focus-visible))_&]:opacity-35'

/** The parts of a space on a scale, with what a clean-up frees, and what there is after it. */
export function SpacePlate({ title, size, stays, gone, limit }: SpacePlateProps) {
  const [box, width = 0] = useWidth()
  const [largest, setLargest] = useState(size)
  if (size > largest) setLargest(size)
  const total = Math.max(limit ?? largest, size)
  const frees = gone.filter(({ size }) => size > 0)
  const after = Math.max(0, size - sum(frees.map(({ size }) => size)))
  const [amount] = inUnit(total)
  const inScale = (bytes: number) => ((bytes / total) * amount).toFixed(1)
  const short = (bytes: number) => `−${inScale(bytes) === '0.0' ? exactBytes(bytes) : inScale(bytes)}`
  const widthOf = (bytes: number) => (bytes / total) * width
  const parts = [
    { title: stays, size: after, text: `${exactBytes(after)}${frees.length > 0 ? ' stay' : ''}`, look: 'bg-ash' },
    ...gone.map(({ title, size }) => ({ title, size, text: short(size), look: `bg-orange ${dimmed}` })),
  ].map((part, index, all) => {
    const hasText = widthOf(part.size) > part.text.length * letter + 14
    return { ...part, hasText, from: sum(all.slice(0, index).map(({ size }) => size)), label: hasText || index === 0 ? part.title : `${part.title} ${part.text}` }
  })
  const shown = parts.filter(({ size }) => size > 0)
  const last = shown.length > 1 ? shown.at(-1) : undefined
  // The last name can begin earlier, at the end of its part. If one has no space above its part, all stand below the scale.
  const reach = (part: (typeof shown)[number]) => part.label.length * letter + 12
  const hangs = last !== undefined && widthOf(last.size) < reach(last)
  const fits = shown.every((part, index) => {
    if (part === last) return true
    const before = shown[index + 1] === last && hangs && last ? reach(last) - widthOf(last.size) : 0
    return widthOf(part.size) - before >= reach(part)
  })
  const sentence = `${title}: ${exactBytes(size)}${limit ? ` of ${exactBytes(limit)}` : ''}. ${frees.length > 0 ? `After Clean up ${exactBytes(after)}. ${frees.map(({ title, size }) => `${title}: ${exactBytes(size)}`).join('. ')}.` : 'Clean up frees nothing.'}`
  return (
    <div className="plate flex flex-wrap items-start gap-x-14 gap-y-6 p-4 md:p-[31px]">
      <div className="flex flex-none items-end gap-4">
        <Figure title={title} size={size} />
        {frees.length > 0 && (
          <>
            <Icon name="arrow" size={16} className="text-bone-3 mb-2" />
            <Figure title="After Clean up" size={after} />
          </>
        )}
      </div>
      <div ref={box} role="img" aria-label={sentence} className="min-w-0 flex-[1_1_420px] max-sm:basis-full">
        {fits && (
          <div className="type-small text-bone-2 relative h-[22px]">
            {shown.map((part) => (
              <span key={part.title} className="absolute top-0 whitespace-nowrap" style={part === last && hangs ? { right: `${(1 - (part.from + part.size) / total) * 100}%` } : { left: `${(part.from / total) * 100}%` }}>
                {part.label}
              </span>
            ))}
          </div>
        )}
        <div className="bg-ground-3 relative h-6">
          {parts.map((part, index) => (
            <div
              key={index}
              className={`absolute inset-y-0 overflow-hidden transition-[left,width,opacity] duration-[600ms,600ms,160ms] ease-in-out ${part.look} ${index > 0 && part.size > 0 ? 'border-ground-0 border-l-2' : ''}`}
              style={{ left: `${(part.from / total) * 100}%`, width: `${(part.size / total) * 100}%` }}
            >
              {part.hasText && <span className={`text-ground-0 type-small absolute top-1 font-semibold whitespace-nowrap ${index > 0 ? 'left-2' : 'left-2.5'}`}>{part.text}</span>}
            </div>
          ))}
        </div>
        <div className="relative mt-1 h-7">
          {ticksOf(total).map(({ at, text }) => (
            <span key={at} className="absolute top-0" style={{ left: `${at * 100}%` }}>
              <span className={`bg-edge block w-px ${text ? 'h-2' : 'h-1'}`} />
              {text && <span className={`type-small text-bone-3 absolute top-2.5 whitespace-nowrap ${at === 0 ? 'left-0' : at > 0.95 ? 'right-0' : '-translate-x-1/2'}`}>{text}</span>}
            </span>
          ))}
        </div>
        {!fits && width > 0 && (
          <ul className="mt-2 flex flex-col gap-1">
            {shown.map((part) => (
              <li key={part.title} className="type-small text-bone-2 flex items-center gap-2">
                <span className={`size-2 flex-none ${part.look}`} />
                {part.title}
                <span className="text-bone-3 ml-auto">{part.text.startsWith('−') ? `−${exactBytes(part.size)}` : part.text}</span>
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  )
}

const Figure = ({ title, size }: { title: string; size: number }) => (
  <div>
    <p className="type-small text-bone-3 font-medium">{title}</p>
    <p className="type-figure-medium mt-1.5 whitespace-nowrap">{exactBytes(size)}</p>
  </div>
)
