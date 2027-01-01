import { timestampFromMs } from '@bufbuild/protobuf/wkt'
import { hoursOf } from './day-layout'
import { bytes, clock, shortDay } from './format'

const day = 86_400_000

/** The times below a chart: every six hours of a day, or else the days for which there is space. The name of a day needs dayWidth pixels. */
export function ticksOf(from: number, to: number, width: number, dayWidth = 56): { time: number; label: string }[] {
  const all = hoursOf(from, to)
  // The edges have no space for the half of a word.
  const fits = (time: number) => ((time - from) / (to - from)) * width >= 16 && ((to - time) / (to - from)) * width >= 16
  if (to - from <= 1.5 * day) return all.filter(fits).map((time) => ({ time, label: clock(timestampFromMs(time)) }))
  const midnights = all.filter((time) => new Date(time).getHours() === 0)
  const step = Math.ceil((midnights.length * dayWidth) / width)
  return midnights.filter((time, index) => (midnights.length - 1 - index) % step === 0 && fits(time)).map((time) => ({ time, label: shortDay(timestampFromMs(time)) }))
}

/** The values at the left of a chart for a share of one core, or of several. */
export function shareScale(highest: number) {
  const top = highest <= 100 ? 100 : Math.ceil(highest / 100) * 100
  return [0, top / 2, top].map((value) => ({ value, label: String(value) }))
}

/** The values for memory, in the unit of the highest one. That is the limit, or else a power of two in MB or GB. */
export function memoryScale(highest: number, limit = 0) {
  const megabyte = 1024 * 1024
  const top = Math.max(limit, 2 ** Math.ceil(Math.log2(Math.max(highest, megabyte))))
  const [, unit = 'MB'] = bytes(top).split(' ')
  const size = 1024 ** ['B', 'KB', 'MB', 'GB', 'TB'].indexOf(unit)
  const label = (value: number) => (value / size).toLocaleString('en-GB', { maximumFractionDigits: 1, useGrouping: false })
  return [0, top / 2, top].map((value) => ({ value, label: label(value) }))
}
