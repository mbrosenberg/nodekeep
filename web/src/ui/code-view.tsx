import type { ReactNode } from 'react'

export interface CodeLine {
  number: number
  text: string
  /** Whether only one of two texts has it. */
  mark?: 'added' | 'removed'
  /** Whether lines are left out before it. */
  gap?: boolean
}

interface CodeViewProps {
  /** What it is, such as the path of a file. */
  title: string
  note?: ReactNode
  action?: ReactNode
  lines: CodeLine[]
  /** A sentence below the lines. */
  foot?: ReactNode
}

const signs = { added: '+', removed: '−' }
const words = { added: 'Added: ', removed: 'Removed: ' }

/** A file to read, with the numbers of its lines. Lines that are new or gone have a sign. */
export function CodeView({ title, note, action, lines, foot }: CodeViewProps) {
  return (
    <div className="plate flex max-h-[75vh] min-h-0 flex-col">
      <div className="border-rule-1 flex min-h-9 flex-wrap items-center gap-x-3 gap-y-1 border-b px-4 py-2">
        <span className="type-mono break-all">{title}</span>
        <span className="type-small text-bone-3">{note}</span>
        <span className="ml-auto flex items-center gap-4">{action}</span>
      </div>
      <div role="region" aria-label={`Lines of ${title}`} tabIndex={0} className="type-mono-small min-h-0 flex-1 overflow-auto py-3">
        <ol className="w-max min-w-full">
          {lines.map(({ number, text, mark, gap }, index) => (
            <li key={index} className={`flex whitespace-pre ${mark === 'removed' ? 'text-bone-3' : ''} ${gap ? 'before:border-rule-1 relative mt-2.5 pt-2 before:absolute before:top-0 before:right-4 before:left-13 sm:before:left-18 before:border-t' : ''}`}>
              <span aria-hidden="true" className="text-bone-3 w-8 flex-none sm:w-11 text-right select-none">
                {number}
              </span>
              <span aria-hidden="true" className="w-5 flex-none text-center sm:w-7 select-none">
                {mark && signs[mark]}
              </span>
              <span className="pr-4">
                {mark && <span className="sr-only">{words[mark]}</span>}
                {text || ' '}
              </span>
            </li>
          ))}
        </ol>
        {foot && <p className="type-small text-bone-3 pt-3 pr-4 pl-13 sm:pl-18 font-sans">{foot}</p>}
      </div>
    </div>
  )
}
