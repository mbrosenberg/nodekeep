const MIB = 2 ** 20
const GB = 10 ** 9

const integer = new Intl.NumberFormat('en-US', { maximumFractionDigits: 0 })
const clock = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit', second: '2-digit' })
const dateTime = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })

export function mib(bytes: number): string {
  return integer.format(bytes / MIB)
}

/** Disk sizes use decimal units, as vendors print them. */
export function gb(bytes: number): string {
  return integer.format(bytes / GB)
}

/** Share of a total from 0 to 100. An unknown or empty total counts as 0. */
export function percent(part: number, total: number): number {
  return total > 0 ? Math.min(100, Math.max(0, (100 * part) / total)) : 0
}

export function uptime(seconds: number): string {
  const days = Math.floor(seconds / 86_400)
  const hours = Math.floor((seconds % 86_400) / 3_600)
  if (days > 0) return `${days}d ${hours}h`
  const minutes = Math.floor((seconds % 3_600) / 60)
  return hours > 0 ? `${hours}h ${minutes}m` : `${minutes}m`
}

const units = ['bytes', 'KiB', 'MiB', 'GiB', 'TiB']

/** A size in the unit that suits it. */
export function size(bytes: number): string {
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit++
  }
  return `${unit === 0 ? value : value.toFixed(1)} ${units[unit]}`
}

/** A number with the noun that it counts. */
export function count(number: number, singular: string, plural = `${singular}s`): string {
  return `${integer.format(number)} ${number === 1 ? singular : plural}`
}

export function duration(startedAt: string, finishedAt: string): string {
  return milliseconds(Date.parse(finishedAt) - Date.parse(startedAt))
}

export function milliseconds(value: number): string {
  const seconds = Math.max(0, Math.round(value / 1_000))
  return seconds < 60 ? `${seconds}s` : `${Math.floor(seconds / 60)}m ${seconds % 60}s`
}

export function timeOfDay(value: string | number): string {
  return clock.format(new Date(value))
}

export function dayAndTime(value: string): string {
  return dateTime.format(new Date(value))
}

// Terminal control sequences: ESC [ ... letter.
// eslint-disable-next-line no-control-regex
const ansi = /\u001b\[[0-9;?]*[ -/]*[@-~]/g

export interface ParsedLog {
  level?: 'debug' | 'info' | 'warn' | 'error'
  text: string
}

/** Removes terminal colors and splits off a leading log level. */
export function parseLog(message: string): ParsedLog {
  const text = message.replace(ansi, '')
  const match = /^\[?(DEBUG|INFO|WARN|WARNING|ERROR|FATAL)\]?:?\s+(.*)$/s.exec(text)
  if (!match?.[1]) return { text }
  const names = { DEBUG: 'debug', INFO: 'info', WARN: 'warn', WARNING: 'warn', ERROR: 'error', FATAL: 'error' } as const
  return { level: names[match[1] as keyof typeof names], text: match[2] ?? '' }
}
