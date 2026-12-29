import { useEffect, useRef, type ReactNode } from 'react'

const levelColors = { debug: 'text-faint', info: 'text-teal-300', warn: 'text-amber', error: 'text-rose' }

export interface LogEntry {
  key: number
  time?: string
  level?: keyof typeof levelColors
  text: string
}

/** Shows log lines and follows the end, unless the user scrolled up to read. */
export function LogView({ label, entries, height, children }: { label: string; entries: LogEntry[]; height: string; children?: ReactNode }) {
  const view = useRef<HTMLDivElement>(null)
  const following = useRef(true)

  useEffect(() => {
    if (view.current && following.current) view.current.scrollTop = view.current.scrollHeight
  }, [entries])

  return (
    <div
      ref={view}
      role="log"
      aria-label={label}
      tabIndex={0}
      onScroll={({ currentTarget: { scrollTop, scrollHeight, clientHeight } }) => {
        following.current = scrollHeight - scrollTop - clientHeight < 24
      }}
      className={`${height} overflow-y-auto rounded-[10px] border border-line bg-canvas px-3 py-2.5 font-mono text-[11.5px] leading-[1.7] [overflow-wrap:anywhere] whitespace-pre-wrap text-slate-300`}
    >
      {entries.map(({ key, time, level, text }) => (
        <div key={key}>
          {time && <span className="text-faint">{time} </span>}
          {level && <span className={levelColors[level]}>{level.toUpperCase().padEnd(6)}</span>}
          <span>{text}</span>
        </div>
      ))}
      {children && <span className="text-faint">{children}</span>}
    </div>
  )
}
