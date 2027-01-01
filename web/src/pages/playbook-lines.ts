import type { ComparedLine } from '../gen/nodekeep/v1/automation_pb'
import type { CodeLine } from '../ui/code-view'

export const linesOf = (content: string): CodeLine[] => content.replace(/\n$/, '').split('\n').map((text, index) => ({ number: index + 1, text }))

/** What differs between a copy and the file on GitHub. The numbers are those of the newer one, or of the older one for a line that is gone. */
export function newerLines(lines: Pick<ComparedLine, 'before' | 'after' | 'text'>[]): CodeLine[] {
  const last = { before: 0, after: 0 }
  return lines.map(({ before, after, text }, index) => {
    const gap = index > 0 && ((before > 0 && before > last.before + 1) || (after > 0 && after > last.after + 1))
    if (before > 0) last.before = before
    if (after > 0) last.after = after
    return { number: after || before, text, mark: before === 0 ? 'added' : after === 0 ? 'removed' : undefined, gap }
  })
}
