import { type Timestamp, timestampMs } from '@bufbuild/protobuf/wkt'

const day = 86_400_000

/** Writes times as the clock of the node shows them, which can be in another zone than the browser. */
export interface NodeTime {
  /** Returns for example "03:00". */
  clock: (at: number) => string
  /** Returns for example "today", "Sunday" for a day of this week, or "12 December". */
  day: (at: number) => string
  /** Returns for example "today 03:00". */
  when: (at: Timestamp) => string
  /** Returns for example "tomorrow", "on Sunday", or "today at 18:00". */
  next: (at: Timestamp) => string
}

const known = new Map<string, NodeTime>()

export function nodeTime(timeZone: string): NodeTime {
  const before = known.get(timeZone)
  if (before) return before
  const zone = { timeZone: timeZone || undefined }
  const time = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit', ...zone })
  // Sweden writes a date so that a program can read it.
  const date = new Intl.DateTimeFormat('sv-SE', { dateStyle: 'short', ...zone })
  const weekday = new Intl.DateTimeFormat('en-GB', { weekday: 'long', ...zone })
  const month = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'long', ...zone })
  const nameOf = (at: number) => {
    const days = Math.round((Date.parse(date.format(at)) - Date.parse(date.format(Date.now()))) / day)
    if (days === 0) return 'today'
    if (days === -1) return 'yesterday'
    if (days === 1) return 'tomorrow'
    return (Math.abs(days) < 7 ? weekday : month).format(at)
  }
  const made: NodeTime = {
    clock: (at) => time.format(at),
    day: nameOf,
    when: (at) => `${nameOf(timestampMs(at))} ${time.format(timestampMs(at))}`,
    next: (at) => {
      const name = nameOf(timestampMs(at))
      if (name === 'today') return `today at ${time.format(timestampMs(at))}`
      return name === 'tomorrow' ? name : `on ${name}`
    },
  }
  known.set(timeZone, made)
  return made
}
