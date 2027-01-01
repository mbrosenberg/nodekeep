import { useMemo } from 'react'
import type { Run } from '../gen/nodekeep/v1/change_pb'
import { wentBack } from '../runs'
import type { LogLine } from '../ui/log'

/**
 * Takes out of the log of a run what the user should know. The warnings at its beginning come from
 * before the first step, so the log itself goes on without them. They say what the change brings, so
 * they are not true any more once it is gone again.
 */
export function partsOf(lines: LogLine[], isBack = false) {
  const others = lines.findIndex((line) => line.level !== 'warning')
  const rest = others < 0 ? [] : lines.slice(others)
  const warnings = (isBack ? rest : lines).filter((line) => line.level === 'warning').map(({ text }) => text)
  return { warnings: [...new Set(warnings)], rest }
}

export function useLogParts(lines: LogLine[], run?: Run) {
  const isBack = run !== undefined && wentBack(run)
  return useMemo(() => partsOf(lines, isBack), [lines, isBack])
}
