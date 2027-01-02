import type { Duration, Timestamp } from '@bufbuild/protobuf/wkt'
import { durationMs, timestampDate, timestampMs } from '@bufbuild/protobuf/wkt'

const time = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' })
const seconds = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit', second: '2-digit' })
const day = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'long' })
const shortDate = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' })
const dayWithYear = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'long', year: 'numeric' })

// Sweden writes a date so that a program can sort it.
const sortable = new Intl.DateTimeFormat('sv-SE', { dateStyle: 'short', timeStyle: 'medium' })

export const clock = (at: Timestamp) => time.format(timestampDate(at))
export const clockWithSeconds = (at: Timestamp) => seconds.format(timestampDate(at))
/** Returns for example "2026-12-03 03:40:05". */
export const dayWithTime = (at: Timestamp) => sortable.format(timestampDate(at))

/** Returns "Today", "Yesterday", "Tomorrow", or the date. */
export function dayOf(at: Timestamp, now = new Date()): string {
  const date = timestampDate(at)
  const midnight = (value: Date) => new Date(value.getFullYear(), value.getMonth(), value.getDate()).getTime()
  const days = Math.round((midnight(date) - midnight(now)) / 86_400_000)
  if (days === 0) return 'Today'
  if (days === -1) return 'Yesterday'
  if (days === 1) return 'Tomorrow'
  return (date.getFullYear() === now.getFullYear() ? day : dayWithYear).format(date)
}

/** Returns for example "3 Dec". */
export const shortDay = (at: Timestamp) => shortDate.format(timestampDate(at))

/** Returns the same for the middle of a sentence. */
export const dayInText = (at: Timestamp) => {
  const name = dayOf(at)
  return /day|Tom/.test(name) ? name.toLowerCase() : name
}

export const isToday = (at: Timestamp) => dayOf(at) === 'Today'

/** Returns for example "on 23 December", or "yesterday". */
export function onDay(at: Timestamp) {
  const name = dayInText(at)
  return /\d/.test(name) ? `on ${name}` : name
}

/** Returns for example "7 January", for a day that is so near that nobody needs the year. */
export const nearDay = (at: Timestamp) => day.format(timestampDate(at))

/** Returns for example "today 03:40". */
export const when = (at: Timestamp) => `${dayInText(at)} ${clock(at)}`

export function duration(milliseconds: number): string {
  const total = Math.max(0, Math.round(milliseconds / 1000))
  if (total < 60) return `${total} s`
  if (total < 3600) return `${Math.floor(total / 60)} min ${total % 60} s`
  return `${Math.floor(total / 3600)} h ${Math.floor((total % 3600) / 60)} min`
}

/** Returns for example "for 41 days", or "since today 03:40" for what has not lasted a day yet. */
export function lasting(since: Timestamp): string {
  const days = Math.floor((Date.now() - timestampMs(since)) / 86_400_000)
  return days < 1 ? `since ${when(since)}` : `for ${count(days, 'day')}`
}

/** Returns for example "84 ms", for an answer. */
export const milliseconds = (time: Duration) => `${Math.max(1, Math.round(durationMs(time)))} ms`

/** Returns how long something has taken, or nothing before its end. */
export const tookOf = (start?: Timestamp, end?: Timestamp) => (start && end ? duration(timestampMs(end) - timestampMs(start)) : '')

/** Returns for example "27 min", for a time of which nobody has to know the seconds. */
export function roughly(milliseconds: number): string {
  const minutes = Math.round(milliseconds / 60_000)
  if (minutes < 1) return 'less than a minute'
  return minutes < 60 ? `${minutes} min` : `${Math.floor(minutes / 60)} h ${minutes % 60} min`
}

export const units = ['B', 'KB', 'MB', 'GB', 'TB']

/** Returns an amount in the unit that suits it, and the place of that unit in the list. */
export function inUnit(amount: number): [amount: number, unit: number] {
  let unit = 0
  while (amount >= 1000 && unit < units.length - 1) {
    amount /= 1024
    unit++
  }
  return [amount, unit]
}

export function bytes(value: bigint | number): string {
  const [number, unit] = inUnit(Number(value))
  return `${number < 10 && unit > 0 ? number.toFixed(1) : Math.round(number)} ${units[unit]}`
}

/** Returns for example "13.5 GB", where somebody adds up or compares amounts. Small ones have as many digits as are wanted. */
export function exactBytes(value: bigint | number, digits = 1): string {
  const [amount, unit] = inUnit(Number(value))
  const decimals = unit < 3 || amount >= 100 ? 0 : amount >= 10 ? 1 : digits
  return `${amount.toFixed(decimals)} ${units[unit]}`
}

/** Returns for example "152 of 238 GB". */
export function part(value: bigint | number, total: bigint | number): string {
  const [amount, unit] = bytes(value).split(' ')
  const all = bytes(total)
  return `${all.endsWith(` ${unit}`) ? amount : `${amount} ${unit}`} of ${all}`
}

/** Returns for example "1 204". */
export const number = (value: number) => value.toLocaleString('en-GB').replaceAll(',', '\u00a0')

export const count = (value: number, singular: string, plural = `${singular}s`) => `${number(value)} ${value === 1 ? singular : plural}`

const names = new Intl.ListFormat('en-GB')

/** Returns for example "Films, Photos and Wiki". */
export const listOf = (values: string[]) => names.format(values)

/** Returns a text with a large first letter, for the start of a sentence. */
export const asStart = (text: string) => text.charAt(0).toUpperCase() + text.slice(1)

/** The history records the subject of a user too. Nobody has to read it. */
export const nameOf = (actor: string) => actor.replace(/ \([^()]*\)$/, '')

/** Returns for example "today 03:40", or "12 December" for what is so old that nobody needs the time. */
export const lately = (at: Timestamp) => (/^\d/.test(dayInText(at)) ? dayInText(at) : when(at))

/** Missing values count as zero. */
export const sum = (values: (number | undefined)[]) => values.reduce<number>((total, value) => total + (value ?? 0), 0)
