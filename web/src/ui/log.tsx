import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { Fragment, memo, type ReactNode, useEffect, useMemo, useRef, useState } from 'react'
import { Button } from './action'
import { clockWithSeconds, count, dayOf, dayWithTime } from './format'
import { Section } from './parts'
import { saveFile } from './save-file'

export interface LogLine {
  /** Tells the line apart from all others of the log. */
  key: number
  time?: Timestamp
  /** Who has written it, if there are several. */
  source?: string
  text: string
  level?: 'problem' | 'warning'
}

/** More lines than anyone reads would make the page slow. The file has all of them. */
const most = 1000

const levels = { problem: 'text-critical', warning: 'text-medium' }

function download(name: string, lines: LogLine[]) {
  const text = lines.map((line) => [line.time && dayWithTime(line.time), line.source, line.text].filter(Boolean).join(' ')).join('\n')
  saveFile(`${name}.log`, text)
}

interface LogProps {
  /** Name of the file when the user downloads it. */
  name: string
  /** Those that fit what the user has chosen. */
  lines: LogLine[]
  /** Whether more lines come. */
  live: boolean
  /** Whether the user has chosen to see only problems. */
  problems: boolean
  onProblems: (problems: boolean) => void
  /** More ways to choose lines. */
  fields?: ReactNode
  /** What to say instead of the number of lines, while they are not there yet. */
  waiting?: string
  /** What is not among the lines. */
  missing?: string
}

const Row = memo(function Row({ line, marked }: { line: LogLine; marked?: boolean }) {
  return (
    <li className={`${marked && line.level === 'problem' ? 'bg-critical-bg' : ''} px-4 py-0.5 max-md:pl-8 max-md:-indent-4 max-md:wrap-anywhere max-md:whitespace-pre-wrap md:flex md:w-max md:min-w-full md:gap-4 md:whitespace-pre ${line.level ? levels[line.level] : ''}`}>
      <span className="text-muted max-md:mr-2">{line.time && clockWithSeconds(line.time)}</span>
      {line.source && <span className="text-primary max-md:mr-2">{line.source}</span>}
      {line.text}
    </li>
  )
})

/** The lines that somebody can see, each with its day if that is another one than before. */
function byDay(lines: LogLine[]) {
  let last = 'Today'
  return lines.slice(-most).map((line) => {
    const day = line.time ? dayOf(line.time) : last
    const changed = day !== last
    last = day
    return { line, day: changed ? day : undefined }
  })
}

const box = 'border-line bg-log overflow-auto rounded-[10px] border py-2 text-[12.5px]'

/** What something has written before it ended, with its problems marked. */
export function LastLines({ name, lines }: { name: string; lines: LogLine[] }) {
  const title = `Last lines of ${name}`
  return (
    <Section title={title} note="kept from the start that failed" actions={<Button word="Download" label={`Download the last lines of ${name}`} onClick={() => download(name, lines)} />}>
      <ol tabIndex={0} aria-label={title} className={`max-h-[50vh] ${box}`}>
        {lines.map((line) => (
          <Row key={line.key} line={line} marked />
        ))}
      </ol>
    </Section>
  )
}

/** Lines of a log. It stays at the end, unless the user looks at something above. */
export const Log = memo(function Log({ name, lines, live, problems, onProblems, fields, waiting, missing }: LogProps) {
  const [follow, setFollow] = useState(true)
  const list = useRef<HTMLOListElement>(null)
  const rows = useMemo(() => byDay(lines), [lines])
  useEffect(() => {
    if (live && follow) list.current?.scrollTo({ top: list.current.scrollHeight })
  }, [lines, live, follow])
  const scrolled = () => {
    const { scrollTop = 0, scrollHeight = 0, clientHeight = 0 } = list.current ?? {}
    setFollow(scrollHeight - scrollTop - clientHeight < 40)
  }
  return (
    <Section
      title="Log"
      note={<span role="status">{waiting ?? [count(lines.length, 'line'), missing].filter(Boolean).join('. ')}</span>}
      actions={
        <>
          <Button word="Only problems" pressed={problems} onClick={() => onProblems(!problems)} />
          {live && <Button word="Follow" pressed={follow} onClick={() => setFollow(!follow)} />}
          <Button word="Download" onClick={() => download(name, lines)} disabled={lines.length === 0} />
        </>
      }
    >
      {fields}
      <ol ref={list} onScroll={scrolled} tabIndex={0} aria-label="Log" className={`max-h-[70vh] ${box}`}>
        {lines.length > most && <li className="text-muted px-4 py-0.5">Download the log to see older lines</li>}
        {rows.map(({ line, day }) => (
          <Fragment key={line.key}>
            {day && <li className="text-muted px-4 py-0.5">{day}</li>}
            <Row line={line} />
          </Fragment>
        ))}
        {!waiting && lines.length === 0 && <li className="text-muted px-4 py-0.5">Nothing.</li>}
        {live && <li className="text-muted px-4 py-0.5">waiting for more output</li>}
      </ol>
    </Section>
  )
})
