import type { LogLine } from '../ui/log'

/**
 * Takes out of the log of a run what the user should know. The warnings at its beginning come from
 * before the first step, so the log itself goes on without them.
 */
export function partsOf(lines: LogLine[]) {
  const others = lines.findIndex((line) => line.level !== 'warning')
  const warnings = lines.filter((line) => line.level === 'warning').map(({ text }) => text)
  return { warnings: [...new Set(warnings)], rest: others < 0 ? [] : lines.slice(others) }
}
