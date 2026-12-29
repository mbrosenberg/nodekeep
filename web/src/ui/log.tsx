import type { Timestamp } from '@bufbuild/protobuf/wkt'
import { memo, useEffect, useMemo, useRef, useState } from 'react'
import { Button } from './action'
import { clockWithSeconds, count } from './format'
import { Section } from './parts'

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
  const text = lines.map((line) => [line.time && clockWithSeconds(line.time), line.source, line.text].filter(Boolean).join(' ')).join('\n')
  const link = document.createElement('a')
  link.href = URL.createObjectURL(new Blob([text], { type: 'text/plain' }))
  link.download = `${name}.log`
  link.click()
  URL.revokeObjectURL(link.href)
}

interface LogProps {
  /** Name of the file when the user downloads it. */
  name: string
  lines: LogLine[]
  /** Whether more lines come. */
  live: boolean
}

const Row = memo(function Row({ line }: { line: LogLine }) {
  return (
    <li className={`flex w-max min-w-full gap-4 px-4 py-0.5 whitespace-pre ${line.level ? levels[line.level] : ''}`}>
      <span className="text-muted">{line.time && clockWithSeconds(line.time)}</span>
      {line.source && <span className="text-primary">{line.source}</span>}
      {line.text}
    </li>
  )
})

/** Lines of a log. It stays at the end, unless the user looks at something above. */
export const Log = memo(function Log({ name, lines, live }: LogProps) {
  const [problems, setProblems] = useState(false)
  const [follow, setFollow] = useState(true)
  const box = useRef<HTMLOListElement>(null)
  const shown = useMemo(() => (problems ? lines.filter((line) => line.level) : lines), [lines, problems])
  useEffect(() => {
    if (live && follow) box.current?.scrollTo({ top: box.current.scrollHeight })
  }, [lines, problems, live, follow])
  const scrolled = () => {
    const { scrollTop = 0, scrollHeight = 0, clientHeight = 0 } = box.current ?? {}
    setFollow(scrollHeight - scrollTop - clientHeight < 40)
  }
  return (
    <Section
      title="Log"
      note={count(shown.length, 'line')}
      actions={
        <>
          <Button word="Only problems" pressed={problems} onClick={() => setProblems(!problems)} />
          {live && <Button word="Follow" pressed={follow} onClick={() => setFollow(!follow)} />}
          <Button word="Download" onClick={() => download(name, lines)} disabled={lines.length === 0} />
        </>
      }
    >
      <ol ref={box} onScroll={scrolled} tabIndex={0} aria-label="Log" className="border-line bg-log max-h-[70vh] overflow-auto rounded-[10px] border py-2 text-[12.5px]">
        {shown.length > most && <li className="text-muted px-4 py-0.5">Download the log to see older lines</li>}
        {shown.slice(-most).map((line) => (
          <Row key={line.key} line={line} />
        ))}
        {live && <li className="text-muted px-4 py-0.5">waiting for more output</li>}
        {!live && shown.length === 0 && <li className="text-muted px-4 py-0.5">Nothing.</li>}
      </ol>
    </Section>
  )
})
