import { useState } from 'react'
import { exactBytes, sum } from './format'
import { Icon } from './icons'
import { Scale } from './scale'
import { ticksOf } from './space-scale'

/** What a clean-up takes away, such as "9 old versions". */
interface Gone {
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

/** The parts of a space on a scale, with what a clean-up frees, and what there is after it. */
export function SpacePlate({ title, size, stays, gone, limit }: SpacePlateProps) {
  const [largest, setLargest] = useState(size)
  if (size > largest) setLargest(size)
  const total = Math.max(limit ?? largest, size)
  const frees = gone.filter(({ size }) => size > 0)
  const after = Math.max(0, size - sum(frees.map(({ size }) => size)))
  const label = `${title}: ${exactBytes(size)}${limit ? ` of ${exactBytes(limit)}` : ''}. ${frees.length > 0 ? `After Clean up ${exactBytes(after)}. ${frees.map(({ title, size }) => `${title}: ${exactBytes(size)}`).join('. ')}.` : 'Clean up frees nothing.'}`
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
      <div className="min-w-0 flex-[1_1_420px] max-sm:basis-full">
        <Scale
          small
          label={label}
          total={total}
          ticks={ticksOf(total)}
          segments={[
            { title: stays, size: after, text: `${exactBytes(after)}${frees.length > 0 ? ' stay' : ''}`, bg: 'bg-ash' },
            ...gone.map(({ title, size }) => ({ title, size, text: `−${exactBytes(size)}`, bg: 'bg-orange', takes: true })),
          ]}
        />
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
